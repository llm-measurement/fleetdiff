// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

type pausePredecessorState uint8

const (
	pauseProcessed pausePredecessorState = iota
	pauseFailed
	pauseUnknownStatus
	pauseRejected
	pauseNonModel
)

// A successful model call is the only processing evidence used by this view.
// Partial failures keep their recorded usage but cannot refresh its clock.
func pausePredecessor(v map[string]string) pausePredecessorState {
	if v["rejection_kind"] != "" {
		return pauseRejected
	}
	if operation(v["call_type"]) == "" {
		return pauseNonModel
	}
	switch v["status"] {
	case "success":
		return pauseProcessed
	case "failure":
		return pauseFailed
	default:
		return pauseUnknownStatus
	}
}

func (s pausePredecessorState) label() string {
	switch s {
	case pauseFailed:
		return "failed_call"
	case pauseRejected:
		return "rejected_call"
	case pauseNonModel:
		return "non_model_call"
	default:
		return "unknown_status"
	}
}
