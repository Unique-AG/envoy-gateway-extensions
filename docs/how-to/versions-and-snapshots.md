# Versions and snapshots

Every published version holds three artifacts under one version number:

- the image `envoy-gateway-ext-authz`
- the service chart `envoy-gateway-ext-authz`
- the gateway chart `envoy-gateway-extensions`

There are two kinds of version:

| Kind | Version | Made when | Use it for |
| --- | --- | --- | --- |
| Release | `X.Y.Z`, with a git tag and a GitHub release | a maintainer merges the release pull request | production and every other environment |
| Snapshot | a pre-release such as `0.2.1-dev.20261212.42.g3f9c2ab` | a change to the service or the charts merges to `main` | test environments that want the newest change |

Production pins a release. A snapshot is not supported.

![How a merge to main becomes a published version: a snapshot workflow on every merge, a release workflow when a maintainer merges the release pull request, both calling the publish pipeline, and a tag and a GitHub release for releases only](img/publish-flow.svg)

Both kinds go through the same steps. The artifacts are staged in a private place, scanned and tested in a sandbox.
Only then are they copied to their public names. A published version never changes.

## Pin a version

Pin one exact version, a release or a snapshot:

```sh
helm upgrade --install envoy-gateway-extensions oci://ghcr.io/unique-ag/helm-charts/envoy-gateway-extensions \
  --version 0.2.1-dev.20261212.42.g3f9c2ab --namespace gateway-system
```

The packages page of the chart lists the versions. To follow snapshots, let Renovate update the pin, or give Helm a
range that admits pre-releases: `>=0.2.1-0 <0.3.0-0` takes the newest snapshot or patch release of the `0.2` line.

## How a snapshot version reads

A snapshot is a pre-release of the next patch version. It sorts after the last release and before the next one, and
it is never `latest`.

<details><summary>Details</summary>

| Part of `0.2.1-dev.20261212.42.g3f9c2ab` | Meaning |
| --- | --- |
| `0.2.1` | the next patch version; `0.1.0` before the first release |
| `20261212` | the UTC date of the build |
| `42` | the run number of the snapshot workflow |
| `g3f9c2ab` | `g` and the first seven hex digits of the commit |

The image label `org.opencontainers.image.revision` holds the full commit. The rules are in
[Snapshot versions](../reference/versioning.md#snapshot-versions).

</details>

## How long a snapshot stays

A snapshot is deleted once it is older than 30 days and not among the newest ten. The cleanup runs weekly, so a
snapshot can stay up to a week longer. Releases are never deleted. A test environment that pins a snapshot moves on
within 30 days, or pins a release.

Which change raises which part of the version is in [Versioning](../reference/versioning.md). How a release is made
is in [Cut a release](cut-a-release.md).
