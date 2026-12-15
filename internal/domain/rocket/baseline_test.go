package rocket

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func meta(ch Channel, n MessageNumber) Metadata {
	return Metadata{
		Channel: ch,
		Number:  n,
		Time:    baseTime.Add(time.Duration(n) * time.Second),
	}
}

func launched(ch Channel, n MessageNumber, speed Speed) Launched {
	return Launched{
		Metadata:    meta(ch, n),
		Type:        "Falcon-9",
		LaunchSpeed: speed,
		Mission:     "ARTEMIS",
	}
}

func increased(ch Channel, n MessageNumber, by Speed) SpeedIncreased {
	return SpeedIncreased{
		Metadata: meta(ch, n),
		By:       by,
	}
}

func decreased(ch Channel, n MessageNumber, by Speed) SpeedDecreased {
	return SpeedDecreased{
		Metadata: meta(ch, n),
		By:       by,
	}
}

func missionChanged(ch Channel, n MessageNumber, m Mission) MissionChanged {
	return MissionChanged{
		Metadata:   meta(ch, n),
		NewMission: m,
	}
}

func exploded(ch Channel, n MessageNumber) Exploded {
	return Exploded{
		Metadata: meta(ch, n),
		Reason:   "PRESSURE_VESSEL_FAILURE",
	}
}

func flight() []Event {
	return []Event{
		launched(channelA, 1, 500),
		increased(channelA, 2, 3000),
		decreased(channelA, 3, 1500),
		missionChanged(channelA, 4, "SHUTTLE_MIR"),
		increased(channelA, 5, 200),
		decreased(channelA, 6, 100),
		exploded(channelA, 7),
	}
}

func recordAll(t *testing.T, r *Rocket, events []Event) {
	t.Helper()
	for _, e := range events {
		_, err := r.Record(e)
		require.NoError(t, err, "record %d", e.Meta().Number)
	}
}
