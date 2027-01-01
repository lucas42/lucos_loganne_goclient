# lucos_loganne_goclient
A golang client for sending events to lucos_loganne

## Usage

```go
import loganne "github.com/lucas42/lucos_loganne_goclient"

// At startup
client, err := loganne.NewFromEnv()
if err != nil {
	log.Fatal(err)
}

// For each event
client.Send(loganne.Event{
	Type:          "imageAdded",
	HumanReadable: "Image added by lucos_arachne",
	Level:         loganne.Detail, // or Routine, Notable, Headline
	Extra:         map[string]any{"imageUrl": imageURL},
})
```

`Send` waits up to 5 seconds, and both logs and returns any failure.  Use `go client.Send(…)` to avoid waiting.

## Environment Variables
`NewFromEnv` returns an error unless all of these are set:

* `SYSTEM` - the system sending events, used as their `source`
* `LOGANNE_ENDPOINT` - the full URL of lucos_loganne's `/events` endpoint
* `KEY_LUCOS_LOGANNE` - the key for lucos_loganne, as provided by lucos_creds

`NewWithKeyLookup` is only for lucos_creds, which holds its own key.

## Testing

    go test ./...

## Releases
Avoid breaking changes: Go only accepts a version 2 if the import path also changes, to end in `/v2`.  Never move or reuse a tag, as Go remembers what each version contained.
