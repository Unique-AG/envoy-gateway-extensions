# Settings of this module's Go checks, read by the root Makefile (unset: all packages, the default floor, no fuzzing).
# Unit tests only: the other packages are the black-box suite and need the sandbox (make test).
UNIT_PKGS := ./internal/... ./kindconfig/
# Below the default floor: set a few points below the measured 58.5% of these packages; raise it as coverage grows.
COVER_FLOOR := 55
