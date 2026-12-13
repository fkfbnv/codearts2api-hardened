package pool

import (
	"testing"
	"time"

	"codearts2api/internal/auth"
	"codearts2api/internal/upstream"
)

func TestStatsCreditsUnknownUntilFetched(t *testing.T) {
	a := auth.New("u1", "user", "domain", "token", "ak", "sk",
		time.Now().Add(time.Hour).Format(time.RFC3339), "", "verifier")
	p, err := New([]*auth.Auth{a}, Config{}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _, credits := p.Stats()
	if credits != nil {
		t.Fatalf("credits=%v, want nil before first fetch", credits)
	}
	if got := p.List()[0]["credits"]; got != nil {
		t.Fatalf("list credits=%v, want nil", got)
	}

	acct := p.Get("u1")
	acct.mu.Lock()
	acct.creditsStat = &upstream.CreditStat{Total: 22600, Used: 6271.65, Remain: 16328.35}
	acct.mu.Unlock()

	_, _, _, _, credits = p.Stats()
	if credits != 16328.35 {
		t.Fatalf("credits=%v, want 16328.35", credits)
	}
	if got := p.List()[0]["credits"]; got != 16328.35 {
		t.Fatalf("list credits=%v, want 16328.35", got)
	}
	if remain, ok := p.CreditsRemainTotal(); !ok || remain != 16328.35 {
		t.Fatalf("CreditsRemainTotal=%v,%v", remain, ok)
	}
}
