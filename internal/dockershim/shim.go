package dockershim

import "errors"

// Domain-level error sentinels surfaced to HTTP handlers (mapped to status codes).

// ErrNodeOffline is returned when a node's tunnel is unavailable.
var ErrNodeOffline = errors.New("node tunnel offline")

// ErrImageInUse is returned when removing an image referenced by containers (HTTP 4090).
var ErrImageInUse = errors.New("image in use: referenced by containers")

// ErrVolumeInUse is returned when deleting a volume mounted by containers.
var ErrVolumeInUse = errors.New("volume in use: mounted by containers")

// ErrNetworkInUse is returned when deleting a network with attached containers.
var ErrNetworkInUse = errors.New("network in use: containers attached")

// ErrExportNoImage is returned when exporting volume data needs a temp mount
// container but the node has no local image to base it on.
var ErrExportNoImage = errors.New("volume export: no local image available for temp container")
