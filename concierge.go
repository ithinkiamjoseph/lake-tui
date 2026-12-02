package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
)

const capturePath = "/functions/v1/ingest-capture"

type captureReply struct {
	Message     string `json:"message"`
	Status      string `json:"status"`
	Destination string `json:"destination"`
	Table       string `json:"table"`
	TargetTable string `json:"target_table"`
	Summary     string `json:"summary"`
	Error       string `json:"error"`
}

func (c *client) fileNote(n note) (string, error) {
	return c.capture(n.Title + "\n\n" + n.Content)
}

// capture sends text to Concierge's ingest-capture, like the lake-capture script,
// and describes where it was filed.
func (c *client) capture(text string) (string, error) {
	if c.CaptureSecret == "" {
		return "", errors.New("set CAPTURE_SECRET in config.json or LAKE_CAPTURE_SECRET")
	}
	body := map[string]string{"raw_text": text, "source": "api"}
	var reply captureReply
	headers := make(http.Header)
	headers.Set("x-capture-secret", c.CaptureSecret)
	_, err := c.request(http.MethodPost, capturePath, c.CaptureSecret, "", body, &reply, headers)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if reply.Error != "" {
		return "", errors.New(reply.Error)
	}
	if reply.TargetTable != "" && reply.Summary != "" {
		return reply.TargetTable + " · " + reply.Summary, nil
	}
	if reply.TargetTable != "" {
		return reply.TargetTable, nil
	}
	if reply.Summary != "" {
		return reply.Summary, nil
	}
	if reply.Message != "" {
		return reply.Message, nil
	}
	switch reply.Status {
	case "review", "needs_review", "saved_for_review", "pending_review":
		return "Saved for review", nil
	}
	destination := reply.Destination
	if destination == "" {
		destination = reply.Table
	}
	if destination != "" {
		if !strings.Contains(destination, ".") {
			destination = "core." + destination
		}
		return "Filed → " + destination, nil
	}
	if reply.Status != "" {
		return "Concierge · " + reply.Status, nil
	}
	return "Sent to Concierge", nil
}
