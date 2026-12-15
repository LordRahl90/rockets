package rocket

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAllowedTransitions(t *testing.T) {
	tests := []struct {
		name       string
		rocket     *Rocket
		event      Event
		want       Result
		wantRocket *Rocket
	}{
		{
			"launch while awaiting launch",
			awaitingRocket(),
			launched(channelA, 1, 7),
			Result{
				Outcome: OutcomeApplied,
				Applied: []Event{
					launched(channelA, 1, 7),
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       7,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 1).Time,
				lastApplied: 1,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"speed increase in flight",
			flyingRocket(),
			increased(channelA, 2, 100),
			Result{
				Outcome: OutcomeApplied,
				Applied: []Event{
					increased(channelA, 2, 100),
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       1100,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 2,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"speed decrease in flight",
			flyingRocket(),
			decreased(channelA, 2, 100),
			Result{
				Outcome: OutcomeApplied,
				Applied: []Event{
					decreased(channelA, 2, 100),
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       900,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 2,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"mission change in flight",
			flyingRocket(),
			missionChanged(channelA, 2, "GEMINI"),
			Result{
				Outcome: OutcomeApplied,
				Applied: []Event{
					missionChanged(channelA, 2, "GEMINI"),
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "GEMINI",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 2,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"explosion in flight",
			flyingRocket(),
			exploded(channelA, 2),
			Result{
				Outcome: OutcomeApplied,
				Applied: []Event{
					exploded(channelA, 2),
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusExploded,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				reason:      "PRESSURE_VESSEL_FAILURE",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 2,
				pending:     map[MessageNumber]Event{},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.rocket.Record(tt.event)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, tt.rocket)
		})
	}
}

func TestIgnoredTransitions(t *testing.T) {
	tests := []struct {
		name       string
		rocket     *Rocket
		event      Event
		want       Result
		wantRocket *Rocket
	}{
		{
			"speed increase while awaiting launch",
			awaitingRocket(),
			increased(channelA, 1, 100),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  increased(channelA, 1, 100),
						Status: StatusAwaitingLaunch,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusAwaitingLaunch,
				lastApplied: 1,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"speed decrease while awaiting launch",
			awaitingRocket(),
			decreased(channelA, 1, 100),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  decreased(channelA, 1, 100),
						Status: StatusAwaitingLaunch,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusAwaitingLaunch,
				lastApplied: 1,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"mission change while awaiting launch",
			awaitingRocket(),
			missionChanged(channelA, 1, "GEMINI"),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  missionChanged(channelA, 1, "GEMINI"),
						Status: StatusAwaitingLaunch,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusAwaitingLaunch,
				lastApplied: 1,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"explosion while awaiting launch",
			awaitingRocket(),
			exploded(channelA, 1),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  exploded(channelA, 1),
						Status: StatusAwaitingLaunch,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusAwaitingLaunch,
				lastApplied: 1,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"second launch in flight",
			flyingRocket(),
			launched(channelA, 2, 7),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  launched(channelA, 2, 7),
						Status: StatusInFlight,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusInFlight,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 1).Time,
				lastApplied: 2,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"launch after explosion",
			explodedRocket(),
			launched(channelA, 3, 7),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  launched(channelA, 3, 7),
						Status: StatusExploded,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusExploded,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				reason:      "PRESSURE_VESSEL_FAILURE",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 3,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"speed increase after explosion",
			explodedRocket(),
			increased(channelA, 3, 100),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  increased(channelA, 3, 100),
						Status: StatusExploded,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusExploded,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				reason:      "PRESSURE_VESSEL_FAILURE",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 3,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"speed decrease after explosion",
			explodedRocket(),
			decreased(channelA, 3, 100),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  decreased(channelA, 3, 100),
						Status: StatusExploded,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusExploded,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				reason:      "PRESSURE_VESSEL_FAILURE",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 3,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"mission change after explosion",
			explodedRocket(),
			missionChanged(channelA, 3, "GEMINI"),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  missionChanged(channelA, 3, "GEMINI"),
						Status: StatusExploded,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusExploded,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				reason:      "PRESSURE_VESSEL_FAILURE",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 3,
				pending:     map[MessageNumber]Event{},
			},
		},
		{
			"second explosion",
			explodedRocket(),
			exploded(channelA, 3),
			Result{
				Outcome: OutcomeIgnored,
				Ignored: []IgnoredEvent{
					{
						Event:  exploded(channelA, 3),
						Status: StatusExploded,
					},
				},
			},
			&Rocket{
				channel:     channelA,
				status:      StatusExploded,
				rocketType:  "Falcon-9",
				speed:       1000,
				mission:     "ARTEMIS",
				reason:      "PRESSURE_VESSEL_FAILURE",
				launchedAt:  meta(channelA, 1).Time,
				updatedAt:   meta(channelA, 2).Time,
				lastApplied: 3,
				pending:     map[MessageNumber]Event{},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.rocket.Record(tt.event)
			require.NoError(t, err)

			assert.Equal(t, tt.want, got)
			assert.Equal(t, tt.wantRocket, tt.rocket)
		})
	}
}

func awaitingRocket() *Rocket {
	return New(channelA)
}

func flyingRocket() *Rocket {
	return &Rocket{
		channel:     channelA,
		status:      StatusInFlight,
		rocketType:  "Falcon-9",
		speed:       1000,
		mission:     "ARTEMIS",
		launchedAt:  meta(channelA, 1).Time,
		updatedAt:   meta(channelA, 1).Time,
		lastApplied: 1,
		pending:     map[MessageNumber]Event{},
	}
}

func explodedRocket() *Rocket {
	return &Rocket{
		channel:     channelA,
		status:      StatusExploded,
		rocketType:  "Falcon-9",
		speed:       1000,
		mission:     "ARTEMIS",
		reason:      "PRESSURE_VESSEL_FAILURE",
		launchedAt:  meta(channelA, 1).Time,
		updatedAt:   meta(channelA, 2).Time,
		lastApplied: 2,
		pending:     map[MessageNumber]Event{},
	}
}
