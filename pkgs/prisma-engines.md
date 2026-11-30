# Prisma engines 5.22.0 (for the e-commerce app)

The app at `~/Projects/E-Comerence/split` pins `prisma@5.22.0` /
`@prisma/client@5.22.0`.

## Why the npm engines do not run

`prisma generate` and `prisma migrate` download generic-Linux ELF binaries:

```
schema-engine: ELF 64-bit LSB pie executable, interpreter /lib64/ld-linux-x86-64.so.2
```

NixOS has no `/lib64/ld-linux-x86-64.so.2`, so every run fails with:

```
Could not start dynamically linked executable: .../schema-engine
NixOS cannot run dynamically linked executables intended for generic linux environments
```

That is why migrations had to be applied by hand with `psql`.

## The fix

`nixpkgs` unstable currently ships prisma-engines **7.x**, which the Prisma 5
CLI refuses. `nixos-24.11` ships **5.22.0**, the exact matching version, already
patched for the Nix store.

```sh
nix build 'github:NixOS/nixpkgs/nixos-24.11#prisma-engines' \
  -o ~/nixos/result-prisma-engines
```

Output: `/nix/store/6dbqw4pwyk72bp5wvpykyw3i956kc6rg-prisma-engines-5.22.0`
(`bin/schema-engine`, `bin/query-engine`, `bin/prisma-fmt`,
`lib/libquery_engine.node`).

The app's `scripts/prisma-env.sh` resolves `~/nixos/result-prisma-engines` and
exports `PRISMA_SCHEMA_ENGINE_BINARY`, `PRISMA_QUERY_ENGINE_LIBRARY` and
`PRISMA_FMT_BINARY`. All `package.json` Prisma scripts go through it:

```sh
npm run db:status
npm run db:migrate
npm run db:generate
npm run dev
```

If the result symlink is collected by GC, rerun the `nix build` above.
