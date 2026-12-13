package rocket

import "time"

type Kind string

const (
	KindLaunched       Kind = "RocketLaunched"
	KindSpeedIncreased Kind = "RocketSpeedIncreased"
	KindSpeedDecreased Kind = "RocketSpeedDecreased"
	KindMissionChanged Kind = "RocketMissionChanged"
	KindExploded       Kind = "RocketExploded"
)

type Metadata struct {
	Channel Channel
	Number  MessageNumber
	Time    time.Time
}

func NewMetadata(channel Channel, number MessageNumber, at time.Time) (Metadata, error) {
	if channel == "" {
		return Metadata{}, ErrInvalidChannel
	}
	if number == 0 {
		return Metadata{}, ErrInvalidMessageNumber
	}
	if at.IsZero() {
		return Metadata{}, ErrInvalidMessageTime
	}
	return Metadata{Channel: channel, Number: number, Time: at}, nil
}

func (m Metadata) Meta() Metadata {
	return m
}

type Event interface {
	Meta() Metadata
	Kind() Kind
	apply(r *Rocket)
}

type Launched struct {
	Metadata
	Type        RocketType
	LaunchSpeed Speed
	Mission     Mission
}

func (Launched) Kind() Kind {
	return KindLaunched
}

func (e Launched) apply(r *Rocket) {
	r.rocketType = e.Type
	r.speed = e.LaunchSpeed
	r.mission = e.Mission
	r.launchedAt = e.Time
}

type SpeedIncreased struct {
	Metadata
	By Speed
}

func (SpeedIncreased) Kind() Kind {
	return KindSpeedIncreased
}

func (e SpeedIncreased) apply(r *Rocket) {
	r.speed = r.speed.Increase(e.By)
}

type SpeedDecreased struct {
	Metadata
	By Speed
}

func (SpeedDecreased) Kind() Kind {
	return KindSpeedDecreased
}

func (e SpeedDecreased) apply(r *Rocket) {
	r.speed = r.speed.Decrease(e.By)
}

type MissionChanged struct {
	Metadata
	NewMission Mission
}

func (MissionChanged) Kind() Kind {
	return KindMissionChanged
}

func (e MissionChanged) apply(r *Rocket) {
	r.mission = e.NewMission
}

type Exploded struct {
	Metadata
	Reason ExplosionReason
}

func (Exploded) Kind() Kind {
	return KindExploded
}

func (e Exploded) apply(r *Rocket) {
	r.reason = e.Reason
}
