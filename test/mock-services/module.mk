# Settings of this module's Go checks, read by make/go.mk (unset: all packages, the default floor, no fuzzing).
# Coverage floor in percent, a few points below the measured 85.8%.
COVER_FLOOR := 80
# package:function of the fuzz targets; make test/fuzz runs each for FUZZTIME.
FUZZ_TARGETS := internal/idp:FuzzTokenEndpoint internal/backend:FuzzEchoSetHeader internal/backend:FuzzIdentityRoles
