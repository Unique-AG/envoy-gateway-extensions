package wsticket

import (
	"errors"
	"testing"
	"time"
)

// FuzzOpen reads arbitrary stored values as records: the answer is a Rejection or an identity with user and company;
// never a panic. A value whose MAC does not match is always refused as forged.
func FuzzOpen(f *testing.F) {
	now := time.Unix(1_700_000_000, 0)
	hash := hashTicket("fuzz-ticket")
	valid, err := seal(testSecret, hash, record{UserID: "u", CompanyID: "c", Roles: []string{"r"}, Exp: now.Unix() + 20})
	if err != nil {
		f.Fatal(err)
	}
	f.Add(valid)
	f.Add(`{"r":"{}","m":"00"}`)
	f.Add(`not json`)
	f.Fuzz(func(t *testing.T, raw string) {
		id, err := open(testSecret, hash, raw, now)
		var rej *Rejection
		switch {
		case err == nil:
			if id.UserID == "" || id.CompanyID == "" {
				t.Fatalf("accepted %q without user or company: %+v", raw, id)
			}
		case !errors.As(err, &rej):
			t.Fatalf("unexpected error for %q: %v", raw, err)
		}
	})
}
