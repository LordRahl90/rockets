package rocket

import "errors"

var (
	ErrInvalidChannel         = errors.New("invalid channel")
	ErrInvalidMessageNumber   = errors.New("invalid message number")
	ErrInvalidMessageTime     = errors.New("invalid message time")
	ErrInvalidRocketType      = errors.New("invalid rocket type")
	ErrInvalidMission         = errors.New("invalid mission")
	ErrInvalidExplosionReason = errors.New("invalid explosion reason")
	ErrInvalidSpeed           = errors.New("invalid speed")
	ErrInvalidStatus          = errors.New("invalid status")
	ErrInvalidSnapshot        = errors.New("invalid snapshot")
	ErrChannelMismatch        = errors.New("event belongs to another rocket")
)
