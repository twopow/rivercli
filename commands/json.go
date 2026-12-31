package commands

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/text"
	"github.com/twopow/rivercli/ops"
)

type jobJSON struct {
	ID           int64                    `json:"id"`
	State        rivertype.JobState       `json:"state"`
	Kind         string                   `json:"kind"`
	Queue        string                   `json:"queue"`
	Priority     int                      `json:"priority"`
	Attempt      int                      `json:"attempt"`
	MaxAttempts  int                      `json:"max_attempts"`
	CreatedAt    time.Time                `json:"created_at"`
	ScheduledAt  time.Time                `json:"scheduled_at"`
	AttemptedAt  *time.Time               `json:"attempted_at"`
	FinalizedAt  *time.Time               `json:"finalized_at"`
	AttemptedBy  []string                 `json:"attempted_by"`
	Tags         []string                 `json:"tags"`
	UniqueKey    *string                  `json:"unique_key"`
	UniqueStates []rivertype.JobState     `json:"unique_states"`
	Args         json.RawMessage          `json:"args"`
	Metadata     json.RawMessage          `json:"metadata"`
	Errors       []rivertype.AttemptError `json:"errors"`
}

func newJobJSON(job *rivertype.JobRow) jobJSON {
	var uniqueKey *string
	if len(job.UniqueKey) > 0 {
		key := hex.EncodeToString(job.UniqueKey)
		uniqueKey = &key
	}
	attempts := make([]rivertype.AttemptError, len(job.Errors))
	for i, attempt := range job.Errors {
		attempt.At = attempt.At.UTC()
		attempts[i] = attempt
	}
	return jobJSON{
		ID: job.ID, State: job.State, Kind: job.Kind, Queue: job.Queue, Priority: job.Priority,
		Attempt: job.Attempt, MaxAttempts: job.MaxAttempts,
		CreatedAt: job.CreatedAt.UTC(), ScheduledAt: job.ScheduledAt.UTC(),
		AttemptedAt: utc(job.AttemptedAt), FinalizedAt: utc(job.FinalizedAt),
		AttemptedBy: list(job.AttemptedBy), Tags: list(job.Tags),
		UniqueKey: uniqueKey, UniqueStates: list(job.UniqueStates),
		Args: raw(job.EncodedArgs), Metadata: raw(job.Metadata), Errors: attempts,
	}
}

type queueJSON struct {
	Name      string          `json:"name"`
	PausedAt  *time.Time      `json:"paused_at"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Metadata  json.RawMessage `json:"metadata"`
}

type (
	countsJSON struct {
		At            time.Time         `json:"at"`
		States        ops.StateCounts   `json:"states"`
		Queues        []queueCountsJSON `json:"queues"`
		Kinds         []kindCountsJSON  `json:"kinds"`
		TopErrors     []errorCountJSON  `json:"top_errors"`
		OldestWaiting *waitingJobJSON   `json:"oldest_waiting"`
	}
	queueCountsJSON struct {
		Name     string          `json:"name"`
		PausedAt *time.Time      `json:"paused_at"`
		States   ops.StateCounts `json:"states"`
	}
	kindCountsJSON struct {
		Kind   string          `json:"kind"`
		States ops.StateCounts `json:"states"`
	}
	errorCountJSON struct {
		Error    string    `json:"error"`
		Count    int64     `json:"count"`
		LatestAt time.Time `json:"latest_at"`
	}
	waitingJobJSON struct {
		ID    int64     `json:"id"`
		Kind  string    `json:"kind"`
		Queue string    `json:"queue"`
		Since time.Time `json:"since"`
	}
)

func newCountsJSON(overview *ops.Overview) countsJSON {
	counts := countsJSON{
		At:        overview.At.UTC(),
		States:    everyState(overview.States),
		Queues:    []queueCountsJSON{},
		Kinds:     []kindCountsJSON{},
		TopErrors: []errorCountJSON{},
	}
	for _, queue := range overview.Queues {
		counts.Queues = append(counts.Queues, queueCountsJSON{queue.Name, utc(queue.PausedAt), everyState(queue.States)})
	}
	for _, kind := range overview.Kinds {
		counts.Kinds = append(counts.Kinds, kindCountsJSON{kind.Kind, everyState(kind.States)})
	}
	for _, top := range overview.TopErrors {
		counts.TopErrors = append(counts.TopErrors, errorCountJSON{top.Error, top.Count, top.LatestAt.UTC()})
	}
	if job := overview.OldestWaiting; job != nil {
		counts.OldestWaiting = &waitingJobJSON{job.ID, job.Kind, job.Queue, job.Since.UTC()}
	}
	return counts
}

func everyState(counts ops.StateCounts) ops.StateCounts {
	every := ops.StateCounts{}
	for _, state := range rivertype.JobStates() {
		every[state] = counts[state]
	}
	return every
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func list[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func raw(b []byte) json.RawMessage {
	if len(b) == 0 {
		return nil
	}
	return b
}

func writeJSON[T any](w io.Writer, values ...T) error {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	for _, value := range values {
		if err := encoder.Encode(value); err != nil {
			return err
		}
	}
	_, err := w.Write(escapeUnsafe(b.Bytes()))
	return err
}

// go leaves these raw inside strings, where a terminal would act on them
func escapeUnsafe(encoded []byte) []byte {
	var b bytes.Buffer
	for _, r := range string(encoded) {
		if r != '\n' && (text.Unsafe(r) || r == '\u2028' || r == '\u2029') {
			_, _ = fmt.Fprintf(&b, `\u%04x`, r)
			continue
		}
		b.WriteRune(r)
	}
	return b.Bytes()
}
