package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"inet.af/netaddr"

	"phenix-apps/util"
	"phenix/store"
	"phenix/types"
	"phenix/util/mm"
)

const appMainEnv = "PHENIX_APP_MIRROR_TEST_MAIN"

// TestMain runs the app itself when a test re-executes the test binary as it.
func TestMain(m *testing.M) {
	if os.Getenv(appMainEnv) != "" {
		main()

		return
	}

	os.Exit(m.Run())
}

func TestFilterVMs(t *testing.T) {
	t.Parallel()

	var (
		log = slog.Default()
		vms = []string{"vm1", "router1", "vm2", "firewall1"}
	)

	getNodeType := func(name string) string {
		switch name {
		case "router1":
			return "router"
		case "firewall1":
			return "firewall"
		default:
			return "vm"
		}
	}

	tests := []struct {
		name     string
		hmd      MirrorHostMetadata
		expected []string
	}{
		{
			name:     "single vlan",
			hmd:      testMetadata([]string{"100"}, false),
			expected: []string{"vm1", "router1", "vm2", "firewall1"},
		},
		{
			name:     "multiple vlans, no mirror routed",
			hmd:      testMetadata([]string{"100", "101"}, false),
			expected: []string{"vm1", "vm2"},
		},
		{
			name:     "multiple vlans, mirror routed",
			hmd:      testMetadata([]string{"100", "101"}, true),
			expected: []string{"vm1", "router1", "vm2", "firewall1"},
		},
		{
			name:     "empty vms",
			hmd:      testMetadata([]string{"100", "101"}, false),
			expected: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var inputVMs []string
			if tt.name != "empty vms" {
				inputVMs = make([]string, len(vms))
				copy(inputVMs, vms)
			}

			got := filterVMs(log, inputVMs, tt.hmd, "target", getNodeType)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestFilterVMs_CaseInsensitive(t *testing.T) {
	t.Parallel()

	log := slog.Default()
	vms := []string{"ROUTER1"}
	hmd := testMetadata([]string{"1", "2"}, false)

	getNodeType := func(_ string) string {
		return "ROUTER"
	}

	got := filterVMs(log, vms, hmd, "target", getNodeType)
	assert.Empty(t, got, "Should filter out ROUTER (case insensitive)")
}

func TestMirrorTapNameUsesConfiguredNameOrRandomFallback(t *testing.T) {
	t.Parallel()

	var configured MirrorAppMetadataV1
	configured.TapName = "guarded-mirror"
	assert.Equal(t, "guarded-mirror", mirrorTapName(configured))

	generated := mirrorTapName(MirrorAppMetadataV1{}) //nolint:exhaustruct // empty metadata exercises defaults
	require.Regexp(t, `^[A-Za-z0-9]{8}-mirror$`, generated)
}

func testMetadata(vlans []string, routed bool) MirrorHostMetadata {
	return MirrorHostMetadata{
		Interface:    "",
		VLANs:        vlans,
		HIL:          nil,
		SetupOVS:     false,
		MirrorRouted: routed,
	}
}

func TestUnusedSubnet(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		used     []string
		expected string
	}{
		{name: "none used", used: nil, expected: "10.248.171.0/24"},
		{name: "run used", used: []string{"10.248.172.0/24", "10.248.171.0/24"}, expected: "10.248.173.0/24"},
		{name: "larger used", used: []string{"10.248.0.0/16"}, expected: "10.249.0.0/24"},
		{name: "smaller used", used: []string{"10.248.171.16/28"}, expected: "10.248.172.0/24"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			used := make([]netaddr.IPPrefix, len(tt.used))
			for i, u := range tt.used {
				used[i] = netaddr.MustParseIPPrefix(u)
			}

			got, err := unusedSubnet(netaddr.MustParseIPPrefix("10.248.171.0/24"), used)
			require.NoError(t, err)
			assert.Equal(t, tt.expected, got.String())
		})
	}
}

//nolint:paralleltest // replaces the phenix store
func TestConfigureClaimsMirrorNetOfNoOtherExperiment(t *testing.T) {
	t.Setenv("PHENIX_STORE_ENDPOINT", "bolt://"+filepath.Join(t.TempDir(), "store.bdb"))

	log := slog.Default()

	// Neither experiment is running, so neither has a status to go by.
	first := testExperiment(t, "first")
	require.NoError(t, configure(log, first))
	assert.Equal(t, "10.248.171.254/24", targetAddress(t, first))
	storeExperiment(t, first)

	// A started experiment without targets holds the network of its taps.
	tapsOnly := testExperiment(t, "taps-only")
	tapsOnly.Spec.Scenario().Apps()[0].SetHosts(nil)
	tapsOnly.Status.SetAppStatus("mirror", MirrorAppStatus{TapName: "taps", Subnet: "10.248.172.0/24", Mirrors: nil})
	storeExperiment(t, tapsOnly)

	second := testExperiment(t, "second")
	require.NoError(t, configure(log, second))
	assert.Equal(t, "10.248.173.254/24", targetAddress(t, second))

	// An experiment keeps its own network when it is configured again.
	require.NoError(t, configure(log, first))
	assert.Equal(t, "10.248.171.254/24", targetAddress(t, first))
}

//nolint:paralleltest // replaces the minimega client
func TestPostStartUsesConfiguredMirrorNet(t *testing.T) {
	// The target is addressed as configure left it, in a network other than the default.
	exp := testExperiment(t, "exp")

	iface := exp.Spec.Topology().FindNodeByName("monitor").AddNetworkInterface("ethernet", "IF0", "mirror")
	iface.SetAddress("10.248.173.254")
	iface.SetMask(24)

	exp.Status.SetSchedule(map[string]string{"monitor": "compute1", "vm1": "compute1"})
	exp.Status.SetVLANs(map[string]int{"EXP_1": 101})

	fake := useFakeMM(t)

	require.NoError(t, postStart(slog.Default(), exp, false))

	var status MirrorAppStatus

	require.NoError(t, exp.Status.ParseAppStatus("mirror", &status))
	assert.Equal(t, "10.248.173.0/24", status.Subnet)
	assert.Equal(t, "capture-mirror", status.TapName)
	assert.Equal(t, 1, fake.taps)

	require.Len(t, fake.shells, 2)
	assert.Contains(t, fake.shells[0], "type=gre options:remote_ip=10.248.173.254")
	assert.Contains(t, fake.shells[1], "select-dst-port=@i0 select-vlan=101")
}

func TestCleanupWithoutStatusDoesNothing(t *testing.T) {
	t.Parallel()

	require.NoError(t, cleanup(slog.Default(), testExperiment(t, "exp"), false))
}

func TestAppExitsNonzeroOnFailure(t *testing.T) {
	t.Parallel()

	stdout, err := runApp(t, "configure", []byte("not an experiment"))

	var exitErr *exec.ExitError

	require.ErrorAs(t, err, &exitErr)
	assert.Equal(t, 1, exitErr.ExitCode())
	assert.Empty(t, stdout)
}

// runApp runs the app as its own process with the experiment on stdin.
func runApp(t *testing.T, stage string, stdin []byte) ([]byte, error) {
	t.Helper()

	exe, err := os.Executable()
	require.NoError(t, err)

	cmd := exec.CommandContext(t.Context(), exe, stage)
	cmd.Env = append(os.Environ(), appMainEnv+"=1", "PHENIX_LOG_FILE=stderr")
	cmd.Stdin = bytes.NewReader(stdin)

	return cmd.Output()
}

// fakeMM answers the cluster commands the app issues. Any other minimega call
// panics on the nil embedded client.
type fakeMM struct {
	mm.MM

	taps   int
	shells []string
}

func (f *fakeMM) TapVLAN(...mm.TapOption) error {
	f.taps++

	return nil
}

func (f *fakeMM) MeshShell(_, cmd string) error {
	f.shells = append(f.shells, cmd)

	return nil
}

func (*fakeMM) GetVMInfo(...mm.Option) mm.VMs {
	var vm mm.VM

	vm.Name = "vm1"
	vm.Networks = []string{"EXP_1 (101)"}
	vm.Taps = []string{"mega_tap0"}

	return mm.VMs{vm}
}

// useFakeMM replaces the minimega client for the test.
func useFakeMM(t *testing.T) *fakeMM {
	t.Helper()

	fake := &fakeMM{MM: nil, taps: 0, shells: nil}
	orig := mm.DefaultMM
	mm.DefaultMM = fake //nolint:reassign // the package offers no other way to replace its client

	t.Cleanup(func() {
		mm.DefaultMM = orig //nolint:reassign // restores the client replaced above
	})

	return fake
}

// testExperiment returns the experiment of the README example, not yet
// configured.
func testExperiment(t *testing.T, name string) *types.Experiment {
	t.Helper()

	body := fmt.Sprintf(`{
		"metadata": {"name": %[1]q},
		"spec": {
			"experimentName": %[1]q,
			"baseDir": "/phenix/experiments/%[1]s",
			"defaultBridge": "phenix",
			"topology": {"nodes": [
				{"type": "VirtualMachine", "general": {"hostname": "monitor"}},
				{"type": "VirtualMachine", "general": {"hostname": "vm1"}}
			]},
			"scenario": {"apps": [{
				"name": "mirror",
				"metadata": {"version": "v1", "tapName": "capture-mirror"},
				"hosts": [{"hostname": "monitor", "metadata": {"interface": "IF0", "vlans": ["EXP_1"]}}]
			}]}
		},
		"status": {}
	}`, name)

	exp, err := util.DecodeExperiment([]byte(body))
	require.NoError(t, err)

	return exp
}

func targetAddress(t *testing.T, exp *types.Experiment) string {
	t.Helper()

	for _, iface := range exp.Spec.Topology().FindNodeByName("monitor").Network().Interfaces() {
		if iface.Name() == "IF0" {
			return fmt.Sprintf("%s/%d", iface.Address(), iface.Mask())
		}
	}

	require.Fail(t, "target interface not found")

	return ""
}

// storeExperiment saves the experiment the way phenix core does after a stage.
func storeExperiment(t *testing.T, exp *types.Experiment) {
	t.Helper()

	body, err := json.Marshal(exp)
	require.NoError(t, err)

	var raw struct {
		Spec   map[string]any `json:"spec"`
		Status map[string]any `json:"status"`
	}

	require.NoError(t, json.Unmarshal(body, &raw))

	c, err := store.NewConfig("experiment/" + exp.Metadata.Name)
	require.NoError(t, err)

	c.Spec = raw.Spec
	c.Status = raw.Status

	require.NoError(t, store.Create(c))
}
