#!/usr/bin/env bash
# spectrum-bypass discover — list live LAN neighbour MACs as pinnedMac
# candidates. Excludes FAILED entries and locally-administered (randomized)
# addresses.
ip - neigh show | while read -r _ip _dev _iface _lladdr mac rest; do
    case "$mac" in
    "" | MISSING | FAILED) continue ;;
    esac
    # locally administered: second byte's low nibble in {2,3,6,7,a,b,e,f}
    n=$(printf "%s" "$mac" | cut -d: -f2 | cut -c1 | tr 'A-F' 'a-f')
    case "$n" in
    2 | 3 | 6 | 7 | a | b | e | f) continue ;;
    esac
    case "$rest" in
    *FAILED*) continue ;;
    esac
    printf '%s  %s\n' "$mac" "$rest"
done | sort -u
