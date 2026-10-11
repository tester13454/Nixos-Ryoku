-- Network identity on quarantine rows (Tier-2 velocity analysis).
--
-- ASN, organization, country, and city-grade coordinates resolved at
-- login from the operator-supplied range table. Zero/empty means the
-- provider was unconfigured or the network unknown: velocity math
-- abstains on zeroes, it never defaults to somewhere. Coordinates are
-- city-grade by construction -- good enough for impossible-travel
-- math, far too coarse to locate anyone.
ALTER TABLE device_quarantine
    ADD COLUMN IF NOT EXISTS asn     BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS org     TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS country TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS lat     DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS lon     DOUBLE PRECISION NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS asn_datacenter BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS asn_proxy      BOOLEAN NOT NULL DEFAULT false;
