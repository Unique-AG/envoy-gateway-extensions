package wsticket

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Unique-AG/envoy-gateway-extensions/services/envoy-gateway-ext-authz/internal/testutil/fakes"
)

var testSecret = []byte("record-secret-of-the-tests")

type clock struct{ now atomic.Int64 }

func newClock() *clock {
	c := &clock{}
	c.now.Store(time.Now().UnixNano())
	return c
}

func (c *clock) Now() time.Time          { return time.Unix(0, c.now.Load()) }
func (c *clock) Advance(d time.Duration) { c.now.Add(int64(d)) }

func newService(store Store, c *clock) *Service {
	return New(Config{Secret: testSecret, TTL: 20 * time.Second, KeyPrefix: "ws_ticket:", now: c.Now}, store)
}

var fullIdentity = Identity{
	UserID: "example-user-2", CompanyID: "example-company", CompanyName: "Example Company",
	CompanyDomain: "example.test", Roles: []string{"viewer"},
}

func reasonOf(err error) string {
	var rej *Rejection
	switch {
	case errors.As(err, &rej):
		return rej.Reason
	case errors.Is(err, ErrStore):
		return "store"
	case err != nil:
		return "other: " + err.Error()
	}
	return ""
}

func TestMintRedeem(t *testing.T) {
	t.Parallel()
	c := newClock()
	store := fakes.NewStore(c.Now)
	svc := newService(store, c)
	tk, err := svc.Mint(t.Context(), fullIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if len(tk) != 43 || strings.ContainsAny(tk, "+/=") {
		t.Errorf("ticket %q, want 43 base64url characters without padding", tk)
	}
	keys := store.Keys()
	if want := "ws_ticket:" + sha256Hex(tk); len(keys) != 1 || keys[0] != want {
		t.Errorf("store keys %v, want [%s]", keys, want)
	}
	got, err := svc.Redeem(t.Context(), tk)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, fullIdentity) {
		t.Errorf("identity %+v, want %+v", got, fullIdentity)
	}
	if got := reasonOf(redeemErr(t, svc, tk)); got != ReasonUnknown {
		t.Errorf("replay: %q, want %q", got, ReasonUnknown)
	}
	if svc.TTL() != 20*time.Second {
		t.Errorf("TTL %s", svc.TTL())
	}
}

func redeemErr(t *testing.T, svc *Service, tk string) error {
	t.Helper()
	_, err := svc.Redeem(t.Context(), tk)
	return err
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestMintedRecordShape(t *testing.T) {
	t.Parallel()
	c := newClock()
	store := fakes.NewStore(c.Now)
	tk, err := newService(store, c).Mint(t.Context(), Identity{UserID: "u", CompanyID: "c"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := store.Get("ws_ticket:" + sha256Hex(tk))
	var env map[string]string
	if err := json.Unmarshal([]byte(raw), &env); err != nil || len(env) != 2 {
		t.Fatalf("envelope %s: want exactly r and m", raw)
	}
	h := hmac.New(sha256.New, testSecret)
	h.Write([]byte(sha256Hex(tk) + "." + env["r"]))
	if env["m"] != hex.EncodeToString(h.Sum(nil)) {
		t.Errorf("m is not HMAC-SHA256(secret, hash.r)")
	}
	var rec map[string]any
	if err := json.Unmarshal([]byte(env["r"]), &rec); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"user_id": "u", "company_id": "c", "exp": float64(c.Now().Add(20 * time.Second).Unix())}
	if !reflect.DeepEqual(rec, want) {
		t.Errorf("record %v, want %v (optional fields left out)", rec, want)
	}
}

// textEnvelope wraps record exactly as given, as another ticket issuer may write it: any key order, escaped slashes,
// exp as an integer, and the MAC over the record text exactly as stored.
func textEnvelope(t *testing.T, secret []byte, tk, record string) string {
	t.Helper()
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(sha256Hex(tk) + "." + record))
	env, err := json.Marshal(map[string]string{"m": hex.EncodeToString(h.Sum(nil)), "r": record})
	if err != nil {
		t.Fatal(err)
	}
	return string(env)
}

func TestRedeemRecordLayout(t *testing.T) {
	t.Parallel()
	c := newClock()
	exp := strconv.FormatInt(c.Now().Add(15*time.Second).Unix(), 10)
	cases := []struct {
		name   string
		record string
		want   Identity
		reason string
	}{
		{
			name: "full record in another key order with escaped slashes",
			record: `{"company_domain":"example.test","exp":` + exp + `,"user_roles":["admin","chat.user"],` +
				`"company_id":"example-company","user_id":"example-user-1","company_name":"Example\/Company"}`,
			want: Identity{
				UserID: "example-user-1", CompanyID: "example-company", CompanyName: "Example/Company",
				CompanyDomain: "example.test", Roles: []string{"admin", "chat.user"},
			},
		},
		{name: "minimal record", record: `{"user_id":"u","exp":` + exp + `,"company_id":"c"}`, want: Identity{UserID: "u", CompanyID: "c"}},
		{name: "expired", record: `{"user_id":"u","company_id":"c","exp":` + strconv.FormatInt(c.Now().Unix(), 10) + `}`, reason: ReasonExpired},
		{name: "exp missing", record: `{"user_id":"u","company_id":"c"}`, reason: ReasonExpired},
		{name: "exp a string", record: `{"user_id":"u","company_id":"c","exp":"` + exp + `"}`, reason: ReasonExpired},
		{name: "user missing", record: `{"company_id":"c","exp":` + exp + `}`, reason: ReasonInvalidIdentity},
		{name: "user empty", record: `{"user_id":"","company_id":"c","exp":` + exp + `}`, reason: ReasonInvalidIdentity},
		{name: "company a number", record: `{"user_id":"u","company_id":5,"exp":` + exp + `}`, reason: ReasonInvalidIdentity},
		{name: "company name null", record: `{"user_id":"u","company_id":"c","company_name":null,"exp":` + exp + `}`, reason: ReasonInvalidIdentity},
		{name: "company domain empty", record: `{"user_id":"u","company_id":"c","company_domain":"","exp":` + exp + `}`, reason: ReasonInvalidIdentity},
		{name: "roles an object", record: `{"user_id":"u","company_id":"c","user_roles":{"a":true},"exp":` + exp + `}`, reason: ReasonInvalidIdentity},
		{name: "roles with an empty one", record: `{"user_id":"u","company_id":"c","user_roles":["a",""],"exp":` + exp + `}`, reason: ReasonInvalidIdentity},
		{name: "roles with a number", record: `{"user_id":"u","company_id":"c","user_roles":[1],"exp":` + exp + `}`, reason: ReasonInvalidIdentity},
		{name: "record naming a consumer", record: `{"user_id":"u","company_id":"c","consumer_id":"x","exp":` + exp + `}`, reason: ReasonInvalidIdentity},
		{name: "record not an object", record: `[1]`, reason: ReasonForged},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := fakes.NewStore(c.Now)
			tk := "foreign-ticket-" + strconv.Itoa(i)
			if _, err := store.Put(t.Context(), "ws_ticket:"+sha256Hex(tk), textEnvelope(t, testSecret, tk, tc.record), time.Minute); err != nil {
				t.Fatal(err)
			}
			got, err := newService(store, c).Redeem(t.Context(), tk)
			if reason := reasonOf(err); reason != tc.reason {
				t.Fatalf("reason %q, want %q", reason, tc.reason)
			}
			if tc.reason == "" && !reflect.DeepEqual(got, tc.want) {
				t.Errorf("identity %+v, want %+v", got, tc.want)
			}
			if _, left := store.Get("ws_ticket:" + sha256Hex(tk)); left {
				t.Errorf("the record is still stored; a redeem must take it whatever its content")
			}
		})
	}
}

func TestRedeemForged(t *testing.T) {
	t.Parallel()
	c := newClock()
	record := `{"user_id":"u","company_id":"c","exp":` + strconv.FormatInt(c.Now().Add(time.Minute).Unix(), 10) + `}`
	cases := []struct {
		name  string
		value func(tk string) string
	}{
		{"other secret", func(tk string) string { return textEnvelope(t, []byte("other"), tk, record) }},
		{"MAC of another ticket", func(string) string { return textEnvelope(t, testSecret, "another", record) }},
		{"record changed after signing", func(tk string) string {
			return strings.Replace(textEnvelope(t, testSecret, tk, record), `\"u\"`, `\"admin\"`, 1)
		}},
		{"not JSON", func(string) string { return "nope" }},
		{"no MAC", func(string) string { return `{"r":"{}"}` }},
		{"MAC a number", func(string) string { return `{"r":"{}","m":1}` }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := fakes.NewStore(c.Now)
			tk := "ticket-" + tc.name
			_, _ = store.Put(t.Context(), "ws_ticket:"+sha256Hex(tk), tc.value(tk), time.Minute)
			if got := reasonOf(redeemErr(t, newService(store, c), tk)); got != ReasonForged {
				t.Errorf("reason %q, want %q", got, ReasonForged)
			}
		})
	}
}

func TestRedeemRefusedWithoutLookup(t *testing.T) {
	t.Parallel()
	store := fakes.NewStore(nil)
	store.SetFail(true)
	svc := newService(store, newClock())
	for _, tk := range []string{"", strings.Repeat("a", maxTicketLen+1)} {
		if got := reasonOf(redeemErr(t, svc, tk)); got != ReasonUnknown {
			t.Errorf("ticket of %d bytes: %q, want %q before any store call", len(tk), got, ReasonUnknown)
		}
	}
}

func TestStoreFailures(t *testing.T) {
	t.Parallel()
	c := newClock()
	store := fakes.NewStore(c.Now)
	svc := newService(store, c)
	tk, err := svc.Mint(t.Context(), fullIdentity)
	if err != nil {
		t.Fatal(err)
	}
	store.SetFail(true)
	if _, err := svc.Mint(t.Context(), fullIdentity); reasonOf(err) != "store" {
		t.Errorf("mint: %v, want ErrStore", err)
	}
	if got := reasonOf(redeemErr(t, svc, tk)); got != "store" {
		t.Errorf("redeem: %q, want store", got)
	}
}

// existingStore reports every key as taken, like SET NX on a key that exists.
type existingStore struct{ *fakes.Store }

func (existingStore) Put(context.Context, string, string, time.Duration) (bool, error) {
	return false, nil
}

func TestMintFailures(t *testing.T) {
	t.Parallel()
	c := newClock()
	if _, err := newService(existingStore{fakes.NewStore(nil)}, c).Mint(t.Context(), fullIdentity); reasonOf(err) != "store" {
		t.Errorf("existing key: %v, want ErrStore", err)
	}
	svc := New(Config{Secret: testSecret, TTL: time.Second, random: iotest.ErrReader(errors.New("no entropy"))}, fakes.NewStore(nil))
	if _, err := svc.Mint(t.Context(), fullIdentity); err == nil || reasonOf(err) == "store" {
		t.Errorf("random source failure: %v, want an error that is not the store's", err)
	}
	for _, id := range []Identity{{CompanyID: "c"}, {UserID: "u"}} {
		if _, err := newService(fakes.NewStore(nil), c).Mint(t.Context(), id); reasonOf(err) != ReasonInvalidIdentity {
			t.Errorf("identity %+v: %v, want %s", id, err, ReasonInvalidIdentity)
		}
	}
}

func TestExpiryInStore(t *testing.T) {
	t.Parallel()
	c := newClock()
	svc := newService(fakes.NewStore(c.Now), c)
	tk, err := svc.Mint(t.Context(), fullIdentity)
	if err != nil {
		t.Fatal(err)
	}
	c.Advance(21 * time.Second)
	if got := reasonOf(redeemErr(t, svc, tk)); got != ReasonUnknown && got != ReasonExpired {
		t.Errorf("after the lifetime: %q, want a refusal", got)
	}
}

func TestDefaults(t *testing.T) {
	t.Parallel()
	svc := New(Config{Secret: testSecret, TTL: 5 * time.Second, KeyPrefix: "p:"}, fakes.NewStore(nil))
	tk, err := svc.Mint(t.Context(), fullIdentity)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Redeem(t.Context(), tk); err != nil {
		t.Fatal(err)
	}
	if got := (&Rejection{ReasonForged}).Error(); !strings.Contains(got, ReasonForged) {
		t.Errorf("message %q lacks the reason", got)
	}
}
