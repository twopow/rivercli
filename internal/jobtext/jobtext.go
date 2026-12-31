package jobtext

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/riverqueue/river/rivertype"

	"github.com/twopow/rivercli/internal/text"
)

type Field struct {
	Name  string
	Value string
}

const StateField = "State"

func Fields(job *rivertype.JobRow) []Field {
	uniqueStates := make([]string, len(job.UniqueStates))
	for i, state := range job.UniqueStates {
		uniqueStates[i] = string(state)
	}
	fields := []Field{
		{"ID", strconv.FormatInt(job.ID, 10)},
		{StateField, string(job.State)},
		{"Kind", job.Kind},
		{"Queue", job.Queue},
		{"Priority", strconv.Itoa(job.Priority)},
		{"Attempt", Attempts(job)},
		{"Created", Time(job.CreatedAt)},
		{"Scheduled", Time(job.ScheduledAt)},
		{"Attempted", OptionalTime(job.AttemptedAt)},
		{"Finalized", OptionalTime(job.FinalizedAt)},
		{"Attempted by", strings.Join(job.AttemptedBy, ", ")},
		{"Tags", strings.Join(job.Tags, ", ")},
		{"Unique key", hex.EncodeToString(job.UniqueKey)},
		{"Unique states", strings.Join(uniqueStates, ", ")},
	}
	for i := range fields {
		fields[i].Value = text.Line(fields[i].Value)
		if fields[i].Value == "" {
			fields[i].Value = "-"
		}
	}
	return fields
}

func Attempts(job *rivertype.JobRow) string {
	return fmt.Sprintf("%d/%d", job.Attempt, job.MaxAttempts)
}

func LatestError(job *rivertype.JobRow) string {
	if n := len(job.Errors); n > 0 {
		return job.Errors[n-1].Error
	}
	return ""
}

func ErrorTitle(attempt rivertype.AttemptError) string {
	return fmt.Sprintf("Error on attempt %d, %s", attempt.Attempt, Time(attempt.At))
}

func Time(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func OptionalTime(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return Time(*t)
}

func ShortAge(age time.Duration) string {
	switch {
	case age < time.Second:
		return "now"
	case age < time.Minute:
		return strconv.Itoa(int(age/time.Second)) + "s"
	case age < time.Hour:
		return strconv.Itoa(int(age/time.Minute)) + "m"
	case age < 100*time.Hour:
		return strconv.Itoa(int(age/time.Hour)) + "h"
	default:
		return strconv.Itoa(int(age/(24*time.Hour))) + "d"
	}
}

func JSON(encoded []byte) string {
	var b bytes.Buffer
	if err := json.Indent(&b, encoded, "", "  "); err != nil {
		return string(encoded)
	}
	return string(EscapeJSON(b.Bytes()))
}

// go leaves these raw inside strings, where a terminal would act on them
func EscapeJSON(encoded []byte) []byte {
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
