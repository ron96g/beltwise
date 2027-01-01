package ui

import (
	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// RecoverySummary is the item's recovery state as the console sees it (ADR-0178): budget used, the history of
// automatic recoveries, the last human stop and the newest stall.
type RecoverySummary struct {
	Used     int                    `json:"used"`
	History  []RecoveryEntrySummary `json:"history,omitempty"`
	LastStop *RecoveryStopSummary   `json:"lastStop,omitempty"`
	Stall    *StallSummary          `json:"stall,omitempty"`
}

// RecoveryEntrySummary is one automatic recovery action.
type RecoveryEntrySummary struct {
	Run     string `json:"run,omitempty"`
	Stage   string `json:"stage,omitempty"`
	Step    string `json:"step,omitempty"`
	Unit    string `json:"unit,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	Class   string `json:"class"`
	Reason  string `json:"reason,omitempty"`
	Action  string `json:"action,omitempty"`
	At      string `json:"at,omitempty"`
}

// RecoveryStopSummary is the stop that last blocked the item for a human: class, reason and resuming action.
type RecoveryStopSummary struct {
	Class  string `json:"class"`
	Reason string `json:"reason,omitempty"`
	Action string `json:"action,omitempty"`
	At     string `json:"at,omitempty"`
}

// StallSummary is the newest stall the engine detected and handled.
type StallSummary struct {
	Reason string `json:"reason"`
	Class  string `json:"class"`
	Action string `json:"action,omitempty"`
	At     string `json:"at,omitempty"`
}

func summariseRecovery(r *factoryv1.RecoveryStatus) *RecoverySummary {
	if r == nil {
		return nil
	}
	out := &RecoverySummary{Used: int(r.Used)}
	for _, e := range r.History {
		at := ""
		if e.At != nil {
			at = e.At.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		out.History = append(out.History, RecoveryEntrySummary{
			Run: e.Run, Stage: e.Stage, Step: e.Step, Unit: e.Unit, Attempt: int(e.Attempt), Class: e.Class, Reason: e.Reason, Action: e.Action, At: at,
		})
	}
	if r.LastStop != nil {
		at := ""
		if r.LastStop.At != nil {
			at = r.LastStop.At.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		out.LastStop = &RecoveryStopSummary{Class: r.LastStop.Class, Reason: r.LastStop.Reason, Action: r.LastStop.Action, At: at}
	}
	if r.Stall != nil {
		at := ""
		if r.Stall.At != nil {
			at = r.Stall.At.UTC().Format("2006-01-02T15:04:05Z07:00")
		}
		out.Stall = &StallSummary{Reason: r.Stall.Reason, Class: r.Stall.Class, Action: r.Stall.Action, At: at}
	}
	return out
}
