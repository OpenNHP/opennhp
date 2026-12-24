"""Verify the demo host's XDP attachment before opening its security group."""
import ipaddress
import json
import sys


PROGRAM = {"server": "xdp_server_prog", "ac": "xdp_white_prog"}


def check(role, private_ip, links):
    # An attachment on another interface, or a pinned but detached program,
    # does not protect the address that receives the demo traffic.
    address = str(ipaddress.IPv4Address(private_ip))
    link, = [link for link in links if any(
        addr["family"] == "inet" and addr["local"] == address
        for addr in link.get("addr_info", [])
    )]
    xdp = link["xdp"]
    program = xdp["prog"]
    # Linux XDP_ATTACHED_SKB (generic mode) is 2.
    return (link["operstate"] == "UP" and "UP" in link["flags"]
            and type(xdp["mode"]) is int and xdp["mode"] == 2
            and program["name"] == PROGRAM[role]
            and type(program["id"]) is int and program["id"] > 0)


if __name__ == "__main__":
    try:
        role, private_ip = sys.argv[1:]
        valid = check(role, private_ip, json.load(sys.stdin))
    except (KeyError, ValueError, TypeError, AttributeError):
        valid = False
    if not valid:
        sys.exit("Cannot verify the expected XDP filter on the demo interface.")
