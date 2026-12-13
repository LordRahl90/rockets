package rocket

import "fmt"

type Status string

const (
	StatusAwaitingLaunch Status = "AWAITING_LAUNCH"
	StatusInFlight       Status = "IN_FLIGHT"
	StatusExploded       Status = "EXPLODED"
)

var transitions = map[Status]map[Kind]Status{
	StatusAwaitingLaunch: {
		KindLaunched: StatusInFlight,
	},
	StatusInFlight: {
		KindSpeedIncreased: StatusInFlight,
		KindSpeedDecreased: StatusInFlight,
		KindMissionChanged: StatusInFlight,
		KindExploded:       StatusExploded,
	},
	StatusExploded: {},
}

func ParseStatus(s string) (Status, error) {
	status := Status(s)
	if _, ok := transitions[status]; !ok {
		return "", fmt.Errorf("%w: %q", ErrInvalidStatus, s)
	}
	return status, nil
}

func (s Status) Visible() bool {
	return s != StatusAwaitingLaunch
}

func (s Status) next(k Kind) (Status, bool) {
	to, ok := transitions[s][k]
	return to, ok
}
