package hivemind

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/kiosk404/echoryn/internal/hivemind/runtime/sessionlog"
)

// replaySession prints the model-visible history derived from a sessionlog file.
// It is a read-only diagnostic: nothing is written back.
func replaySession(path string) error {
	return writeReplay(os.Stdout, path)
}

func writeReplay(w io.Writer, path string) error {
	events, err := sessionlog.NewStore(path).Load()
	if err != nil {
		return fmt.Errorf("replay: %w", err)
	}
	msgs, err := sessionlog.DeriveMessages(events)
	if err != nil {
		return fmt.Errorf("replay: %w", err)
	}

	fmt.Fprintf(w, "session: %s (%d events, %d messages)\n", path, len(events), len(msgs))
	for i, m := range msgs {
		fmt.Fprintf(w, "%3d %-9s %s\n", i+1, m.Role, oneLine(m.Text()))
		for _, tc := range m.ToolCalls() {
			fmt.Fprintf(w, "             tool: %s %s\n", tc.Name, oneLine(string(tc.Args)))
		}
	}
	return nil
}

func oneLine(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", " "), "\n", " ")
	const limit = 200
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "..."
}
