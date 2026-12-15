//go:build e2e

package e2e

import "time"

const (
	launched       = "RocketLaunched"
	speedIncreased = "RocketSpeedIncreased"
	speedDecreased = "RocketSpeedDecreased"
	missionChanged = "RocketMissionChanged"
	exploded       = "RocketExploded"

	statusInFlight = "IN_FLIGHT"
	statusExploded = "EXPLODED"

	applied   = "applied"
	buffered  = "buffered"
	duplicate = "duplicate"
	ignored   = "ignored"
	pending   = "pending"
)

type metadata struct {
	Channel       string    `json:"channel"`
	MessageNumber uint64    `json:"messageNumber"`
	MessageTime   time.Time `json:"messageTime"`
	MessageType   string    `json:"messageType"`
}

type envelope struct {
	Metadata metadata `json:"metadata"`
	Message  any      `json:"message"`
}

type launchPayload struct {
	Type        string `json:"type"`
	LaunchSpeed int64  `json:"launchSpeed"`
	Mission     string `json:"mission"`
}

type speedPayload struct {
	By int64 `json:"by"`
}

type missionPayload struct {
	NewMission string `json:"newMission"`
}

type explodedPayload struct {
	Reason string `json:"reason"`
}

type outcomeResponse struct {
	Outcome string `json:"outcome"`
}

type healthResponse struct {
	Status string `json:"status"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type rocket struct {
	Channel           string    `json:"channel"`
	Type              string    `json:"type"`
	Speed             int64     `json:"speed"`
	Mission           string    `json:"mission"`
	Status            string    `json:"status"`
	ExplosionReason   string    `json:"explosionReason"`
	LaunchedAt        time.Time `json:"launchedAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
	LastMessageNumber uint64    `json:"lastMessageNumber"`
}

type messageRecord struct {
	MessageNumber uint64     `json:"messageNumber"`
	MessageType   string     `json:"messageType"`
	MessageTime   time.Time  `json:"messageTime"`
	State         string     `json:"state"`
	ProcessedAt   *time.Time `json:"processedAt"`
}

type pageMetadata struct {
	Page         int   `json:"page"`
	PageSize     int   `json:"pageSize"`
	TotalRecords int64 `json:"totalRecords"`
	TotalPages   int64 `json:"totalPages"`
}

type messagesPage struct {
	Metadata pageMetadata    `json:"metadata"`
	Data     []messageRecord `json:"data"`
}

type wantMessage struct {
	number uint64
	kind   string
	state  string
}

type flight struct {
	channel string
}
