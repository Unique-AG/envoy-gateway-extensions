# 0002 Build the sandbox on kind and Tilt with pluggable modules

## Status

Accepted

## Context

A gateway can only be judged from outside: by the requests it answers, the headers it sets and how it behaves while its
pods restart. The sandbox has to run the same way on a laptop and in CI, on amd64 and arm64, without access to a shared
environment. It also has to host more than one gateway and more than one CNI, because the aim is to compare a
replacement with the current gateway.

The options were a shell-driven setup, a single Helm umbrella chart, a Docker Compose stack without Kubernetes, and a
kind cluster with Tilt. Compose and an umbrella chart cannot show Kubernetes behaviour such as scheduling, drains and
network policy. A shell-driven setup does not order stages by readiness and is not allowed in this repository.

## Decision

`make sandbox/cluster` creates the Docker network and a kind cluster, and Tilt installs everything inside it as one ordered
chain of real Helm releases and manifests, each stage waiting for the previous one to be ready. The CNI and the gateway
are modules under `dev/sandbox/cni/` and `dev/sandbox/gateways/`: a folder with a `Tiltfile` and fixed files, selected by name in
`dev/sandbox/config/settings.env`. Adding a module changes neither `dev/sandbox/Tiltfile` nor the Makefile.

## Consequences

- A green `make sandbox/start` proves the chain, and the same chain runs locally and in CI.
- The suite can exercise scheduling, drains and network policy on a multi-node cluster.
- A new gateway is a folder that satisfies the contract in [dev/sandbox/README.md](../../dev/sandbox/README.md#module-contract),
  so a comparison needs no change to the shared parts.
- The sandbox depends on Docker and on a few CLIs, which `make tools/install` pins and installs, and a run takes minutes
  rather than seconds.
- The ingress path of a laptop differs from a production load balancer. The sandbox makes the difference explicit
  instead of hiding it: Cilium announces a LoadBalancer address and a forwarder carries the host ports to it.
