package mcauth

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The bots' saved sign-ins sit on their volumes under these names. A change to
// how the name is derived, or to what a token file may hold, leaves a bot
// asking for a device-code login and offline until someone completes it. The
// names are literals on purpose: deriving them here would follow the change.
func TestFileStore_LoadsTheBotsSavedSignIns(t *testing.T) {
	for username, file := range map[string]string{
		"fwb-afk-bot":   "token-fwb-afk-bot-f496f565.json",
		"fwb-afk-bot-2": "token-fwb-afk-bot-2-db037fe8.json",
	} {
		t.Run(username, func(t *testing.T) {
			dir := t.TempDir()
			sample := `{"access_token":"sample-access","token_type":"bearer",` +
				`"refresh_token":"sample-refresh","expiry":"2026-01-02T03:04:05.000000006Z","expires_in":3600}`
			if err := os.WriteFile(filepath.Join(dir, file), []byte(sample), 0o600); err != nil {
				t.Fatal(err)
			}

			tok, err := fileStore(t, dir, username).Load(context.Background())
			if err != nil {
				t.Fatalf("Load from %s: %v", file, err)
			}
			want := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
			if tok.AccessToken != "sample-access" || tok.TokenType != "bearer" ||
				tok.RefreshToken != "sample-refresh" || !tok.Expiry.Equal(want) {
				t.Errorf("token = %+v", tok)
			}
		})
	}
}
