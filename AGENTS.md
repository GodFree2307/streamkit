# Repository Guidelines

## Project Structure

Open Stream Dashboard runs a local Go server for a browser dashboard and an OBS chat overlay. `main.go` embeds the `web/` directory, registers the HTTP routes, and broadcasts demo messages using Server-Sent Events. The dashboard in `web/index.html` sends `POST /demo`. The transparent overlay in `web/chat.html` subscribes to `GET /events`. Handler tests live in `main_test.go`.

## Build, Test, and Local Development

Use Go 1.26 or later. Run these commands from the repository root.

- `go run .` starts the dashboard at `http://127.0.0.1:8787/`. Restart after editing embedded files.
- `go build -o open-stream-dashboard.exe .` builds the executable on Windows.
- `go test ./...` runs all tests.
- `go vet ./...` checks for common Go mistakes.

## Coding Style and Naming

Run `gofmt` on changed Go files. Use short, descriptive names and keep package-private identifiers lowercase. Use two spaces for JavaScript and CSS indentation. Render chat content as text to prevent markup in messages from executing. Keep the server bound to loopback and preserve host and origin checks.

## Testing

Use Go’s `testing` and `net/http/httptest` packages. Name tests after observable behavior, such as `TestDemoRejectsForeignOrigin`. For bug fixes, reproduce the failure in a test before applying the fix. For overlay changes, open the dashboard and `/chat.html` together and confirm that both receive the same test message.

## Commits and Pull Requests

Use short imperative subjects such as `Add chat overlay preview`. Every AI-assisted commit must credit each participating AI with a separate `Co-authored-by` trailer. Leave a blank line before the trailers. For Codex, use the following line.

    Co-authored-by: Codex <noreply@openai.com>

In pull requests, describe the change, link related issues, and list the checks you ran. Include screenshots for visible interface changes.
