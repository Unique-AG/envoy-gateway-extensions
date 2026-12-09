# Settings of this module's Go checks, read by the root Makefile (unset: all packages, the default floor, no fuzzing).
# Below the default floor: set a few points below the measured 60.5%; images-multiarch shells out to docker and git,
# which the unit tests leave out.
COVER_FLOOR := 55
