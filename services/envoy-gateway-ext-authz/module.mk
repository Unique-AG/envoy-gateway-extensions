# Settings of this module's Go checks, read by make/go.mk (unset: all packages, no fuzzing).
# Coverage floor in percent: an authorization service keeps its decision paths under test.
COVER_FLOOR := 85
# package:function of the fuzz targets; make test/fuzz runs each for FUZZTIME.
FUZZ_TARGETS := internal/authz:FuzzCredentials internal/authz/jwt:FuzzVerify internal/authz/jwt:FuzzParseKeySet internal/authz/jwt/wsticket:FuzzOpen
