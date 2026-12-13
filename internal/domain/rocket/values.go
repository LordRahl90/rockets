package rocket

import (
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
)

type Channel string

func NewChannel(s string) (Channel, error) {
	id, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return "", fmt.Errorf("%w: %q", ErrInvalidChannel, s)
	}
	return Channel(id.String()), nil
}

func (c Channel) String() string {
	return string(c)
}

type MessageNumber uint64

func NewMessageNumber(n uint64) (MessageNumber, error) {
	if n == 0 || n > math.MaxInt64 {
		return 0, fmt.Errorf("%w: %d", ErrInvalidMessageNumber, n)
	}
	return MessageNumber(n), nil
}

type RocketType string

func NewRocketType(s string) (RocketType, error) {
	if strings.TrimSpace(s) == "" {
		return "", ErrInvalidRocketType
	}
	return RocketType(s), nil
}

type Mission string

func NewMission(s string) (Mission, error) {
	if strings.TrimSpace(s) == "" {
		return "", ErrInvalidMission
	}
	return Mission(s), nil
}

type ExplosionReason string

func NewExplosionReason(s string) (ExplosionReason, error) {
	if strings.TrimSpace(s) == "" {
		return "", ErrInvalidExplosionReason
	}
	return ExplosionReason(s), nil
}

type Speed int64

func NewSpeed(n int64) (Speed, error) {
	if n < 0 {
		return 0, fmt.Errorf("%w: %d", ErrInvalidSpeed, n)
	}
	return Speed(n), nil
}

func (s Speed) Increase(by Speed) Speed {
	if by > math.MaxInt64-s {
		return math.MaxInt64
	}
	return s + by
}

func (s Speed) Decrease(by Speed) Speed {
	if by >= s {
		return 0
	}
	return s - by
}
