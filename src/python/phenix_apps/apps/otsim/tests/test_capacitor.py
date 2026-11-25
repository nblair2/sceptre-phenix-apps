"""Tests for the default capacitor points of the power-distribution infrastructure."""

import lxml.etree as ET
from box import Box

from phenix_apps.apps.otsim.device import FieldDeviceServer
from phenix_apps.apps.otsim.infrastructure import Infrastructure
from phenix_apps.apps.otsim.protocols.dnp3 import DNP3
from phenix_apps.apps.otsim.protocols.modbus import Modbus

NODE = Box(
    {
        "metadata": {
            "dnp3": [{"name": "OpenDSS/cap1", "type": "capacitor"}],
            "modbus": [{"name": "OpenDSS/cap1", "type": "capacitor"}],
        },
        "topology": {
            "network": {"interfaces": [{"name": "IF0", "address": "10.0.0.1"}]}
        },
    }
)

CONTROL_POINTS = {
    "controls": ("bo", "coil"),
    "auto": ("bo", "coil"),
    "on_setting": ("ao", "holding"),
    "off_setting": ("ao", "holding"),
    "status": ("bi", "discrete"),
    "reactive_power": ("ai", "input"),
}


def registers():
    device = FieldDeviceServer(NODE)
    device.process({})
    return device.registers


def dnp3_points():
    server = DNP3()
    server.init_xml_root("server", NODE)
    server.init_outstation_xml()
    server.registers_to_xml(registers()["dnp3"])

    kinds = {
        ("input", "analog"): "ai",
        ("output", "analog"): "ao",
        ("input", "binary"): "bi",
        ("output", "binary"): "bo",
    }
    return {
        point.findtext("tag"): (kinds[point.tag, point.get("type")], point)
        for point in server.outstn
        if point.tag in ("input", "output")
    }


def modbus_registers():
    server = Modbus()
    server.init_xml_root("server", NODE)
    server.registers_to_xml(registers()["modbus"])
    return {reg.findtext("tag"): reg for reg in server.root.findall("register")}


def test_capacitor_control_points_use_the_right_dnp3_kinds():
    points = dnp3_points()

    for var, (kind, _) in CONTROL_POINTS.items():
        assert points[f"cap1.{var}"][0] == kind, var

    # existing points keep their addresses
    assert points["cap1.setpt"][0] == "ao"
    assert points["cap1.setpt"][1].findtext("address") == "0"
    assert points["cap1.voltage"][1].findtext("address") == "0"


def test_capacitor_control_points_use_the_right_modbus_registers():
    regs = modbus_registers()

    for var, (_, typ) in CONTROL_POINTS.items():
        assert regs[f"cap1.{var}"].get("type") == typ, var

    assert regs["cap1.setpt"].get("type") == "holding"
    assert regs["cap1.setpt"].findtext("address") == "40001"
    assert regs["cap1.on_setting"].findtext("scaling") == "-2"
    assert regs["cap1.reactive_power"].findtext("scaling") == "-2"


def test_capacitor_writes_go_to_the_federate_endpoint():
    doc = ET.Element("io")
    devices = {"OpenDSS/cap1": {"type": "capacitor", "endpoint": "OpenDSS/updates"}}
    Infrastructure({}).io_module_xml(doc, "power-distribution", devices)

    subs = {
        sub.findtext("tag"): sub.findtext("type") for sub in doc.findall("subscription")
    }
    assert subs["cap1.controls"] == "boolean"
    assert subs["cap1.on_setting"] == "double"
    assert subs["cap1.reactive_power"] == "double"

    writes = [
        tag.get("key") for tag in doc.findall("endpoint[@name='OpenDSS/updates']/tag")
    ]
    assert writes == [
        "cap1.setpt",
        "cap1.controls",
        "cap1.auto",
        "cap1.on_setting",
        "cap1.off_setting",
    ]
