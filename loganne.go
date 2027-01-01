// Package loganne sends events to lucos_loganne.
//
// Create one client at startup with NewFromEnv, then call Send for each event.
// A Client is safe for concurrent use.
package loganne

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

// Level is how prominent an event is.  If it's left empty, Loganne treats the event as Routine.
type Level string

const (
	Detail   Level = "detail"
	Routine  Level = "routine"
	Notable  Level = "notable"
	Headline Level = "headline"
)

// Event is one event to send to Loganne.
type Event struct {
	Type          string // required
	HumanReadable string // required
	Level         Level
	URL           string // a page about whatever the event concerns
	// Extra holds further fields for the top level of the event.  It can't set
	// source, type, humanReadable, level or url: those are ignored.
	// Everything here is sent as it is, so never include anything secret.
	Extra map[string]any
}

// Client sends events to Loganne.
type Client struct {
	system    string
	endpoint  string
	lookupKey func() (string, error)
	http      *http.Client
}

// NewFromEnv returns a client configured by the SYSTEM, LOGANNE_ENDPOINT and
// KEY_LUCOS_LOGANNE environment variables.  It returns an error naming the
// first of them which is missing or empty.
func NewFromEnv() (*Client, error) {
	for _, name := range []string{"SYSTEM", "LOGANNE_ENDPOINT", "KEY_LUCOS_LOGANNE"} {
		if env(name) == "" {
			return nil, fmt.Errorf("%s environment variable not set", name)
		}
	}
	key := env("KEY_LUCOS_LOGANNE")
	return NewWithKeyLookup(func() (string, error) { return key, nil }), nil
}

// NewWithKeyLookup is only for lucos_creds, which holds its own key and has to
// run without one.  Every other system should use NewFromEnv.
//
// It calls lookupKey for every event, so that a replaced key is picked up.  It
// never fails: if there's no key, or SYSTEM or LOGANNE_ENDPOINT isn't set, Send
// returns an error and sends nothing.  Errors from lookupKey are logged, so they
// mustn't include the key or anything else secret.
func NewWithKeyLookup(lookupKey func() (string, error)) *Client {
	return &Client{
		system:    env("SYSTEM"),
		endpoint:  env("LOGANNE_ENDPOINT"),
		lookupKey: lookupKey,
		http: &http.Client{
			Timeout: 5 * time.Second,
			// A redirect isn't followed, so the key only goes to the configured endpoint
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Surrounding whitespace isn't valid in a header
func env(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}

// Send sends an event, waiting up to 5 seconds for Loganne to accept it.
// Any failure is logged as well as returned, so callers may ignore the error.
// To avoid waiting, use "go client.Send(event)".
func (c *Client) Send(event Event) error {
	err := c.send(event)
	if err != nil {
		slog.Error("Could not send event to Loganne", "type", event.Type, "error", err)
	}
	return err
}

func (c *Client) send(event Event) error {
	if event.Type == "" || event.HumanReadable == "" {
		return errors.New("an event needs a Type and HumanReadable")
	}
	switch event.Level {
	case "", Detail, Routine, Notable, Headline:
	default:
		return fmt.Errorf("unknown level %q", event.Level)
	}
	if c.system == "" {
		return errors.New("SYSTEM environment variable not set")
	}
	if c.endpoint == "" {
		return errors.New("LOGANNE_ENDPOINT environment variable not set")
	}
	key, err := c.lookupKey()
	if err != nil {
		return fmt.Errorf("could not look up the key: %w", err)
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return errors.New("there's no key for Loganne")
	}

	fields := map[string]any{}
	for name, value := range event.Extra {
		switch name {
		case "source", "type", "humanReadable", "level", "url":
		default:
			fields[name] = value
		}
	}
	fields["source"] = c.system
	fields["type"] = event.Type
	fields["humanReadable"] = event.HumanReadable
	if event.Level != "" {
		fields["level"] = event.Level
	}
	if event.URL != "" {
		fields["url"] = event.URL
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return err
	}

	request, err := http.NewRequest(http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("User-Agent", c.system)
	request.Header.Set("Authorization", "Bearer "+key)
	response, err := c.http.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	// Reading the body lets the connection be reused
	io.Copy(io.Discard, io.LimitReader(response.Body, 64*1024))
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return fmt.Errorf("Loganne rejected the event with status %d", response.StatusCode)
	}
	return nil
}
