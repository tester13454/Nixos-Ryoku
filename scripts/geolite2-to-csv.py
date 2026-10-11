#!/usr/bin/env python3
"""Convert MaxMind GeoLite2 CSV exports to the quarantine range format.

Inputs (free GeoLite2 downloads, account required):
  GeoLite2-Country-Blocks-IPv4.csv   (network,geoname_id,...)
  GeoLite2-Country-Locations-en.csv   (geoname_id,country_iso_code,...latitude,longitude)
  GeoLite2-ASN-Blocks-IPv4.csv        (network,autonomous_system_number,autonomous_system_organization)

Output CSV (cidr,asn,org,country,lat,lon,datacenter,proxy):
  datacenter/proxy default false -- they are operator annotations, not
  something MaxMind exports. Mark known hosting ranges by hand afterwards
  (or join your own ASN feed); an unmarked range simply abstains from
  those two evidence bits.

Usage:
  python3 scripts/geolite2-to-csv.py <blocks-country> <locations> <blocks-asn> > /var/lib/platform/geoasn.csv

The file is city-grade by construction: good enough for
impossible-travel math, far too coarse to locate anyone. Only IPv4
ranges are emitted; IPv6 is skipped, not misfiled (same rule as the
loader).
"""

import csv
import ipaddress
import sys


def load_locations(path):
    loc = {}
    with open(path, newline="", encoding="utf-8") as f:
        for row in csv.DictReader(f):
            gid = (row.get("geoname_id") or "").strip()
            if not gid:
                continue
            loc[gid] = (
                (row.get("country_iso_code") or "").strip().upper(),
                (row.get("latitude") or "0").strip() or "0",
                (row.get("longitude") or "0").strip() or "0",
            )
    return loc


def load_asn(path):
    table = {}
    with open(path, newline="", encoding="utf-8") as f:
        for row in csv.DictReader(f):
            net = (row.get("network") or "").strip()
            if not net:
                continue
            try:
                norm = str(ipaddress.ip_network(net, strict=False))
            except ValueError:
                continue
            table[norm] = (
                (row.get("autonomous_system_number") or "0").strip(),
                (row.get("autonomous_system_organization") or "").strip(),
            )
    return table


def main(blocks_country, locations, blocks_asn):
    loc = load_locations(locations)
    asn = load_asn(blocks_asn)
    out = csv.writer(sys.stdout)
    out.writerow(["cidr", "asn", "org", "country", "lat", "lon", "datacenter", "proxy"])
    with open(blocks_country, newline="", encoding="utf-8") as f:
        for row in csv.DictReader(f):
            net = (row.get("network") or "").strip()
            if not net:
                continue
            try:
                norm = str(ipaddress.ip_network(net, strict=False))
            except ValueError:
                continue
            country, lat, lon = loc.get((row.get("geoname_id") or "").strip(), ("", "0", "0"))
            asn_no, org = asn.get(norm, ("0", ""))
            out.writerow([norm, asn_no, org, country, lat, lon, "false", "false"])


if __name__ == "__main__":
    if len(sys.argv) != 4:
        sys.exit("usage: geolite2-to-csv.py <blocks-country> <locations> <blocks-asn>")
    main(*sys.argv[1:4])
