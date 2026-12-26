// Events the engine sends out: console output, errors and solves.

package engine

// Event carries console output, errors and solve notifications to a consumer.
type Event struct {
	Type    string      `json:"type"`
	Payload interface{} `json:"payload"`
}

// FlagFoundEvent identifies a question solved in a session.
type FlagFoundEvent struct {
	SessionID  string `json:"session_id"`
	QuestionID string `json:"question_id"`
}
