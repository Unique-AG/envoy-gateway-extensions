// Package wsticket mints and redeems single-use WebSocket tickets. The store key, the record layout and its MAC are a
// fixed contract, so a ticket minted by another issuer on the same store and secret is redeemed here and the reverse.
package wsticket

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"
)

// ErrStore means the ticket store failed, so a ticket could not be minted or redeemed.
var ErrStore = errors.New("ticket store unavailable")

// Rejection reasons, fixed so they can label metrics.
const (
	ReasonUnknown         = "ticket_unknown"
	ReasonForged          = "ticket_forged"
	ReasonExpired         = "ticket_expired"
	ReasonInvalidIdentity = "ticket_invalid_identity"
)

// Rejection is a ticket refused on its own merits.
type Rejection struct {
	Reason string
}

func (r *Rejection) Error() string { return "ticket rejected: " + r.Reason }

const (
	ticketBytes = 32
	// maxTicketLen bounds what is hashed and looked up; a minted ticket has 43 characters.
	maxTicketLen = 256
)

// Identity is what a ticket carries from the mint to the upgrade.
type Identity struct {
	UserID        string
	CompanyID     string
	CompanyName   string
	CompanyDomain string
	Roles         []string
}

// Store keeps the ticket records.
type Store interface {
	// Put stores value under key for ttl unless key exists, and reports whether it stored it.
	Put(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
	// Take returns the value of key and deletes it in one atomic step; found is false for a missing key.
	Take(ctx context.Context, key string) (value string, found bool, err error)
}

// Config sets the record secret, the lifetime and the store key prefix.
type Config struct {
	Secret    []byte
	TTL       time.Duration // whole seconds
	KeyPrefix string
	// Tests of this package pin the clock and the entropy.
	now    func() time.Time // nil: time.Now
	random io.Reader        // nil: crypto/rand
}

// Service mints and redeems tickets.
type Service struct {
	cfg   Config
	store Store
}

// New returns a Service over store.
func New(cfg Config, store Store) *Service {
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if cfg.random == nil {
		cfg.random = rand.Reader
	}
	return &Service{cfg: cfg, store: store}
}

// TTL is the lifetime of a minted ticket.
func (s *Service) TTL() time.Duration { return s.cfg.TTL }

// Mint stores a signed record of id under a new ticket and returns the ticket. An identity without user or company
// returns a *Rejection; a store failure wraps ErrStore.
func (s *Service) Mint(ctx context.Context, id Identity) (string, error) {
	if id.UserID == "" || id.CompanyID == "" {
		return "", &Rejection{ReasonInvalidIdentity}
	}
	raw := make([]byte, ticketBytes)
	if _, err := io.ReadFull(s.cfg.random, raw); err != nil {
		return "", fmt.Errorf("generate a ticket: %w", err)
	}
	t := base64.RawURLEncoding.EncodeToString(raw)
	rec := record{
		UserID:        id.UserID,
		CompanyID:     id.CompanyID,
		CompanyName:   id.CompanyName,
		CompanyDomain: id.CompanyDomain,
		Roles:         id.Roles,
		Exp:           s.cfg.now().Add(s.cfg.TTL).Unix(),
	}
	hash := hashTicket(t)
	envelope, err := seal(s.cfg.Secret, hash, rec)
	if err != nil {
		return "", err
	}
	stored, err := s.store.Put(ctx, s.cfg.KeyPrefix+hash, envelope, s.cfg.TTL)
	if err != nil {
		return "", fmt.Errorf("store the ticket: %w: %w", ErrStore, err)
	}
	if !stored {
		return "", fmt.Errorf("store the ticket: the key exists: %w", ErrStore)
	}
	return t, nil
}

// Redeem takes the record of t from the store, so t never works twice, and returns its identity. A missing, forged,
// expired or malformed record returns a *Rejection; a store failure wraps ErrStore.
func (s *Service) Redeem(ctx context.Context, t string) (Identity, error) {
	if t == "" || len(t) > maxTicketLen {
		return Identity{}, &Rejection{ReasonUnknown}
	}
	hash := hashTicket(t)
	raw, found, err := s.store.Take(ctx, s.cfg.KeyPrefix+hash)
	if err != nil {
		return Identity{}, fmt.Errorf("take the ticket: %w: %w", ErrStore, err)
	}
	if !found {
		return Identity{}, &Rejection{ReasonUnknown}
	}
	return open(s.cfg.Secret, hash, raw, s.cfg.now())
}

func hashTicket(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// record is the identity record of the ticket contract; the optional fields are left out when empty.
type record struct {
	UserID        string   `json:"user_id"`
	CompanyID     string   `json:"company_id"`
	CompanyName   string   `json:"company_name,omitempty"`
	CompanyDomain string   `json:"company_domain,omitempty"`
	Roles         []string `json:"user_roles,omitempty"`
	Exp           int64    `json:"exp"`
}

// envelope holds the record as a JSON string and its MAC: HMAC-SHA256 over "<ticket hash>.<record>", hex encoded.
type envelope struct {
	R string `json:"r"`
	M string `json:"m"`
}

func mac(secret []byte, hash, rec string) string {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(hash + "." + rec))
	return hex.EncodeToString(h.Sum(nil))
}

func seal(secret []byte, hash string, rec record) (string, error) {
	r, err := json.Marshal(rec)
	if err != nil {
		return "", fmt.Errorf("encode the ticket record: %w", err)
	}
	out, err := json.Marshal(envelope{R: string(r), M: mac(secret, hash, string(r))})
	if err != nil {
		return "", fmt.Errorf("encode the ticket envelope: %w", err)
	}
	return string(out), nil
}

// open checks the envelope's MAC before it reads the record, then the lifetime and the identity, with the rules of
// the ticket contract: user and company are non-empty strings, the optional strings are non-empty when present, roles
// are non-empty strings, and a record naming a consumer (consumer_id) is refused, as this service has no consumers.
func open(secret []byte, hash, raw string, now time.Time) (Identity, error) {
	var env envelope
	if err := json.Unmarshal([]byte(raw), &env); err != nil || env.R == "" || env.M == "" {
		return Identity{}, &Rejection{ReasonForged}
	}
	if !hmac.Equal([]byte(env.M), []byte(mac(secret, hash, env.R))) {
		return Identity{}, &Rejection{ReasonForged}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(env.R), &fields); err != nil || fields == nil {
		return Identity{}, &Rejection{ReasonForged}
	}
	var exp float64
	if err := json.Unmarshal(fields["exp"], &exp); err != nil || math.IsNaN(exp) || float64(now.Unix()) >= exp {
		return Identity{}, &Rejection{ReasonExpired}
	}
	var id Identity
	ok := requiredString(fields, "user_id", &id.UserID) &&
		requiredString(fields, "company_id", &id.CompanyID) &&
		optionalString(fields, "company_name", &id.CompanyName) &&
		optionalString(fields, "company_domain", &id.CompanyDomain) &&
		roles(fields["user_roles"], &id.Roles)
	if _, consumer := fields["consumer_id"]; consumer || !ok {
		return Identity{}, &Rejection{ReasonInvalidIdentity}
	}
	return id, nil
}

func requiredString(fields map[string]json.RawMessage, name string, out *string) bool {
	raw, ok := fields[name]
	return ok && json.Unmarshal(raw, out) == nil && isString(raw) && *out != ""
}

func optionalString(fields map[string]json.RawMessage, name string, out *string) bool {
	raw, ok := fields[name]
	return !ok || (json.Unmarshal(raw, out) == nil && isString(raw) && *out != "")
}

func roles(raw json.RawMessage, out *[]string) bool {
	if raw == nil {
		return true
	}
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("[")) || json.Unmarshal(raw, out) != nil {
		return false
	}
	for _, r := range *out {
		if r == "" {
			return false
		}
	}
	return true
}

// isString tells a JSON string from null, which json.Unmarshal into a string accepts silently.
func isString(raw json.RawMessage) bool {
	return bytes.HasPrefix(bytes.TrimSpace(raw), []byte(`"`))
}
