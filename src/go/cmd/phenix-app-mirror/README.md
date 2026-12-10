### mirror

The `mirror` app configures cluster-wide packet mirroring for specific VLANs
to a specific interface on a predefined node using GRE tunnels.

At experiment creation it addresses the target interface in the mirror
network, creating the interface if the topology lacks it. At start it creates,
on each cluster host running VMs of the experiment, a tap on the mirror VLAN, a
GRE (or ERSPAN) port to each target and an OVS mirror that feeds the port. At
stop it removes them.

For example, let's assume the app is configured as follows in the scenario
file:

```yaml
apiVersion: phenix.sandia.gov/v2
kind: Scenario
metadata:
  name: foobar
  annotations:
    topology: traffic-gen
spec:
  apps:
  - name: mirror
    metadata:
      version: v1
      tapName: capture-mirror
    hosts:
    - hostname: monitor
      metadata:
        interface: IF0
        vlans:
        - EXP_1
```

Given the above configuration, `IF0` of the `monitor` VM is put on the `mirror`
VLAN with the address `10.248.171.254/24`. Each cluster host gets a tap named
`capture-mirror` with an address counted up from `10.248.171.1`, and mirrors to
`monitor` the packets delivered to the VMs it runs that have an interface in
the `EXP_1` VLAN.

| App metadata field | Default | Meaning |
| --- | --- | --- |
| `mirrorNet` | `10.248.171.0/24` | First network to try for the taps and target interfaces. The app takes the next network of the same size that no other experiment, running or not, has as its mirror network. A value without a prefix length is a `/24`. |
| `mirrorBridge` | the experiment's default bridge | OVS bridge the tunnel ports and mirrors are added to. |
| `mirrorVLAN` | `mirror` | VLAN alias that carries the tunnels to the targets. |
| `tapName` | random `<8 chars>-mirror` | Host tap name created on each cluster host for the mirror network. Set it in `v1` metadata when another host-side control needs to know the tap name before `post-start`; it must be a safe Linux interface name of at most 15 characters. |
| `erspan.enabled` | `false` | Use ERSPAN tunnels in place of GRE. |
| `erspan.version` | none | `1` or `2`; required with `erspan.enabled`. |
| `erspan.index` | `0` | ERSPAN v1 index. |
| `erspan.direction`, `erspan.hwid` | `0` | ERSPAN v2 direction and hardware ID. |

Without `version: v1` the app reads these fields, other than `tapName`, from
under a `directGRE` key.

| Host metadata field | Default | Meaning |
| --- | --- | --- |
| `interface` | required | Interface on the target VM that receives mirrored traffic. This is not the cluster-host mirror tap name. |
| `vlans` | none | VLAN aliases to mirror to the target. |
| `hilInterfaces` | none | OVS ports on the cluster hosts, such as hardware-in-the-loop interfaces, to mirror as well. |
| `forceMirrorRouted` | `false` | Mirror the router and firewall interfaces too when `vlans` lists more than one VLAN. |
| `setupOVS` | `false` | Inject a startup script into the Linux target VM that creates an OVS bridge `phenix` with a GRE port `sniffer`. |

#### What is captured

A mirror selects the packets a cluster host delivers to a VM, so a
conversation is whole only when both of its ends are mirrored. Routers and
firewalls are the nodes of type `Router` or `Firewall`.

| `vlans` | Routers and firewalls | Within the VLANs | To or from other networks |
| --- | --- | --- | --- |
| one | mirrored | both directions | both directions |
| several | not mirrored | both directions | inbound only, and nothing sent to a router or firewall itself |
| several, with `forceMirrorRouted` | mirrored | both directions; traffic routed between two of the VLANs is captured twice, once in each | both directions |

#### Troubleshooting

| Error | Cause and fix |
| --- | --- |
| `adding GRE tunnel <port> from cluster host <host>: ... (File exists)` | OVS already has a tunnel port to the same target address on that cluster host: another experiment has the same mirror network, or a failed start left a port behind. Delete and recreate the experiment to give it a free network, or remove the leftover port with `ovs-vsctl del-port`. |
| `target interfaces are in different mirror networks: [...]` | The target interfaces were readdressed after the experiment was created. Delete and recreate the experiment. |
| `initializing store: unknown store scheme ''` | `PHENIX_STORE_ENDPOINT` is not set, as when running `configure` by hand. Set it to the endpoint of the phēnix store. |
| `no interface specified for host <host>` | The host entry has no `interface`. |

#### Limitations

- The mirror network is chosen when the experiment is created. Experiments
  created at the same moment can choose the same one; the second to start on a
  cluster host they share then fails with the first error above.
- A mirror selects the VM taps present at start. A VM redeployed afterwards is
  not mirrored until the experiment is restarted.
- `setupOVS` is skipped for Windows targets.
