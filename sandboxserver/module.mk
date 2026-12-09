# Settings of this module's Go checks, read by the root Makefile (unset: all packages, the default floor, no fuzzing).
# Coverage floor in percent, a few points below the measured 84.6%.
COVER_FLOOR := 80
# package:function of the fuzz targets; make fuzz runs each for FUZZTIME.
FUZZ_TARGETS := internal/idp:FuzzTokenEndpoint internal/backend:FuzzEchoSetHeader internal/backend:FuzzIdentityRoles
