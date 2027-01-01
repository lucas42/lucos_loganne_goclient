package loganne

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type received struct {
	header http.Header
	body   map[string]any
}

// server answers every event with status, recording what it was sent, and
// points the environment variables at itself
func server(t *testing.T, status int) (requests func() []received) {
	var mu sync.Mutex
	var all []received
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := received{header: r.Header}
		data, _ := io.ReadAll(r.Body)
		json.Unmarshal(data, &got.body)
		mu.Lock()
		all = append(all, got)
		mu.Unlock()
		if status >= 300 && status < 400 {
			w.Header().Set("Location", "/elsewhere")
		}
		w.WriteHeader(status)
		w.Write([]byte("response body"))
	}))
	t.Cleanup(s.Close)
	t.Setenv("SYSTEM", "lucos_test")
	t.Setenv("LOGANNE_ENDPOINT", s.URL+"/events")
	t.Setenv("KEY_LUCOS_LOGANNE", " test-key\n")
	return func() []received {
		mu.Lock()
		defer mu.Unlock()
		return all
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}

func fromEnv(t *testing.T) *Client {
	client, err := NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return client
}

var event = Event{Type: "testEvent", HumanReadable: "Something happened"}

func TestSendsEventWithKey(t *testing.T) {
	requests := server(t, http.StatusAccepted)
	err := fromEnv(t).Send(Event{
		Type:          "testEvent",
		HumanReadable: "Something happened",
		Level:         Notable,
		URL:           "https://example.com/thing",
		Extra:         map[string]any{"imageUrl": "https://example.com/image", "source": "other", "type": "other"},
	})
	if err != nil {
		t.Fatal(err)
	}
	got := requests()[0]
	for name, value := range map[string]string{"Authorization": "Bearer test-key", "User-Agent": "lucos_test", "Content-Type": "application/json"} {
		if got.header.Get(name) != value {
			t.Errorf("%s was %q", name, got.header.Get(name))
		}
	}
	expected := map[string]any{"source": "lucos_test", "type": "testEvent", "humanReadable": "Something happened", "level": "notable", "url": "https://example.com/thing", "imageUrl": "https://example.com/image"}
	if !reflect.DeepEqual(got.body, expected) {
		t.Errorf("body was %v", got.body)
	}
}

func TestEmptyFieldsAreLeftOutAndCannotBeSetByExtra(t *testing.T) {
	requests := server(t, http.StatusAccepted)
	withExtra := event
	withExtra.Extra = map[string]any{"level": "headline", "url": "https://example.com/"}
	if err := fromEnv(t).Send(withExtra); err != nil {
		t.Fatal(err)
	}
	expected := map[string]any{"source": "lucos_test", "type": "testEvent", "humanReadable": "Something happened"}
	if got := requests()[0].body; !reflect.DeepEqual(got, expected) {
		t.Errorf("body was %v", got)
	}
}

func TestRefusesToStartWithoutEachVariable(t *testing.T) {
	for _, name := range []string{"SYSTEM", "LOGANNE_ENDPOINT", "KEY_LUCOS_LOGANNE"} {
		for _, value := range []string{"", " \n"} {
			server(t, http.StatusAccepted)
			t.Setenv(name, value)
			_, err := NewFromEnv()
			if err == nil || err.Error() != name+" environment variable not set" {
				t.Errorf("%s=%q gave %v", name, value, err)
			}
		}
	}
}

func TestRefusesIncompleteEvents(t *testing.T) {
	requests := server(t, http.StatusAccepted)
	client := fromEnv(t)
	for _, bad := range []Event{{HumanReadable: "x"}, {Type: "x"}, {Type: "x", HumanReadable: "x", Level: "loud"}} {
		if client.Send(bad) == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
	if len(requests()) != 0 {
		t.Error("something was sent")
	}
}

func TestRejectedEventIsLogged(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect, http.StatusUnauthorized, http.StatusInternalServerError} {
		requests := server(t, status)
		logs := captureLogs(t)
		err := fromEnv(t).Send(event)
		if err == nil {
			t.Fatalf("%d gave %v", status, err)
		}
		for _, expected := range []string{"level=ERROR", "type=testEvent", "status " + strconv.Itoa(status)} {
			if !strings.Contains(logs.String(), expected) {
				t.Errorf("%q not logged: %s", expected, logs)
			}
		}
		for _, secret := range []string{"test-key", "response body"} {
			if strings.Contains(logs.String()+err.Error(), secret) {
				t.Errorf("%q was logged or returned", secret)
			}
		}
		if len(requests()) != 1 {
			t.Errorf("%d was followed", status)
		}
	}
}

func TestTimeout(t *testing.T) {
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer s.Close()
	defer close(release)
	t.Setenv("SYSTEM", "lucos_test")
	t.Setenv("LOGANNE_ENDPOINT", s.URL)
	t.Setenv("KEY_LUCOS_LOGANNE", "test-key")
	logs := captureLogs(t)
	client := fromEnv(t)
	if client.http.Timeout != 5*time.Second {
		t.Errorf("timeout was %v", client.http.Timeout)
	}
	client.http.Timeout = 50 * time.Millisecond
	err := client.Send(event)
	var timeout interface{ Timeout() bool }
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("gave %v", err)
	}
	if strings.Contains(logs.String()+err.Error(), "test-key") {
		t.Error("key was logged or returned")
	}
}

func TestKeyIsNeverLoggedWhenItCannotBeSent(t *testing.T) {
	requests := server(t, http.StatusAccepted)
	t.Setenv("KEY_LUCOS_LOGANNE", "secret-start\nsecret-end")
	logs := captureLogs(t)
	err := fromEnv(t).Send(event)
	if err == nil {
		t.Fatal("no error")
	}
	if strings.Contains(logs.String()+err.Error(), "secret") {
		t.Errorf("key was logged or returned: %s", logs)
	}
	if len(requests()) != 0 {
		t.Error("something was sent")
	}
}

func TestKeyIsLookedUpForEveryEvent(t *testing.T) {
	requests := server(t, http.StatusAccepted)
	t.Setenv("KEY_LUCOS_LOGANNE", "")
	keys := []string{"first\n", "second"}
	calls := 0
	client := NewWithKeyLookup(func() (string, error) {
		calls++
		return keys[calls-1], nil
	})
	client.Send(event)
	client.Send(event)
	got := requests()
	if len(got) != 2 || got[0].header.Get("Authorization") != "Bearer first" || got[1].header.Get("Authorization") != "Bearer second" {
		t.Errorf("sent %v", got)
	}
}

func TestKeyLookupClientSendsNothingWhenItCannot(t *testing.T) {
	lookupError := errors.New("datastore unavailable")
	found := func() (string, error) { return "test-key", nil }
	for name, test := range map[string]struct {
		unset  string
		lookup func() (string, error)
		logged string
	}{
		"failed lookup": {"", func() (string, error) { return "", lookupError }, "datastore unavailable"},
		"no key":        {"", func() (string, error) { return " ", nil }, "no key"},
		"no system":     {"SYSTEM", found, "SYSTEM"},
		"no endpoint":   {"LOGANNE_ENDPOINT", found, "LOGANNE_ENDPOINT"},
	} {
		t.Run(name, func(t *testing.T) {
			requests := server(t, http.StatusAccepted)
			if test.unset != "" {
				t.Setenv(test.unset, "")
			}
			logs := captureLogs(t)
			err := NewWithKeyLookup(test.lookup).Send(event)
			if err == nil || !strings.Contains(logs.String(), test.logged) {
				t.Errorf("gave %v, logged %s", err, logs)
			}
			if len(requests()) != 0 {
				t.Error("something was sent")
			}
		})
	}
}
