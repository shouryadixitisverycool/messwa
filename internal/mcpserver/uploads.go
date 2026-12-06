package mcpserver

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"

	"messwa/internal/accounts"
	"messwa/internal/upi"
)

const (
	maxUploadBytes            = upi.MaxQR // 5 MB per file
	maxGlobalUploadBytes      = 100 << 20 // 100 MB global memory cap
	maxUploadsPerUser         = 5         // per user cap (stored + in-flight)
	maxInflightUploadsPerUser = 2         // concurrent in-flight uploads per user
	uploadTTL                 = 15 * time.Minute
)

var uploadReadTimeout = 30 * time.Second

var (
	errTooManyUserUploads = errors.New("too many concurrent uploads for this account; wait for an in-flight upload to finish")
	errUploadBufferFull   = errors.New("upload buffer full; try again shortly")
)

type uploadEntry struct {
	id        string
	userID    int64
	mime      string
	data      []byte
	createdAt time.Time
	expiresAt time.Time
}

// UploadMeta is returned by POST /mcp/uploads.
type UploadMeta struct {
	UploadID  string `json:"upload_id"`
	MIME      string `json:"mime"`
	Bytes     int    `json:"bytes"`
	ExpiresAt string `json:"expires_at"`
}

// UploadStore keeps short-lived, user-bound, single-use QR image uploads in
// memory with strict global and per-user caps.
type UploadStore struct {
	mu             sync.Mutex
	now            func() time.Time
	byID           map[string]*uploadEntry
	order          []string // oldest first for eviction
	total          int64
	reserved       int64
	inflightByUser map[int64]int
}

func NewUploadStore() *UploadStore {
	return &UploadStore{
		now:            time.Now,
		byID:           map[string]*uploadEntry{},
		inflightByUser: map[int64]int{},
	}
}

func (u *UploadStore) pruneLocked(now time.Time) {
	kept := u.order[:0]
	for _, id := range u.order {
		e, ok := u.byID[id]
		if !ok {
			continue
		}
		if !now.Before(e.expiresAt) {
			delete(u.byID, id)
			u.total -= int64(len(e.data))
			continue
		}
		kept = append(kept, id)
	}
	u.order = kept
}

func (u *UploadStore) evictForLocked(need int64) bool {
	u.pruneLocked(u.now())
	evicted := 0
	for u.total+u.reserved+need > maxGlobalUploadBytes && evicted < len(u.order) {
		oldest := u.order[evicted]
		evicted++
		if e, ok := u.byID[oldest]; ok {
			delete(u.byID, oldest)
			u.total -= int64(len(e.data))
		}
	}
	if evicted > 0 {
		remaining := copy(u.order, u.order[evicted:])
		clear(u.order[remaining:])
		u.order = u.order[:remaining]
	}
	return u.total+u.reserved+need <= maxGlobalUploadBytes
}

// uploadReservation tracks bytes and per-user concurrency reserved up front for
// an in-flight HTTP upload.
type uploadReservation struct {
	store  *UploadStore
	userID int64
	n      int64
	done   bool
}

func (r *uploadReservation) releaseLocked() {
	if r == nil || r.store == nil || r.done {
		return
	}
	r.done = true
	r.store.reserved -= r.n
	if c := r.store.inflightByUser[r.userID] - 1; c > 0 {
		r.store.inflightByUser[r.userID] = c
	} else {
		delete(r.store.inflightByUser, r.userID)
	}
}

func (r *uploadReservation) Release() {
	if r == nil || r.store == nil {
		return
	}
	r.store.mu.Lock()
	r.releaseLocked()
	r.store.mu.Unlock()
}

func (u *UploadStore) trimUserLocked(userID int64, limit int) {
	for {
		count := 0
		var oldest string
		for _, eid := range u.order {
			if e := u.byID[eid]; e != nil && e.userID == userID {
				if oldest == "" {
					oldest = eid
				}
				count++
			}
		}
		if count <= limit || oldest == "" {
			return
		}
		if e, ok := u.byID[oldest]; ok {
			delete(u.byID, oldest)
			u.total -= int64(len(e.data))
			u.removeOrderLocked(oldest)
		}
	}
}

// Reserve claims byte budget and a per-user in-flight slot before buffering an
// HTTP upload body. In-flight uploads count against both the per-user cap and
// the global memory cap so one user cannot starve other accounts with slow
// unfinished requests.
func (u *UploadStore) Reserve(userID int64, n int64) (*uploadReservation, error) {
	if n <= 0 || n > maxUploadBytes {
		return nil, errors.New("upload must be between 1 byte and 5 MB")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.pruneLocked(u.now())
	inflight := u.inflightByUser[userID]
	if inflight >= maxInflightUploadsPerUser {
		return nil, errTooManyUserUploads
	}
	// Evict this user's own oldest stored uploads before considering global
	// eviction so stored + in-flight stays within maxUploadsPerUser.
	allowedStored := max(0, maxUploadsPerUser-(inflight+1))
	u.trimUserLocked(userID, allowedStored)
	if !u.evictForLocked(n) {
		return nil, errUploadBufferFull
	}
	u.reserved += n
	u.inflightByUser[userID] = inflight + 1
	return &uploadReservation{store: u, userID: userID, n: n}, nil
}

func (u *UploadStore) Put(userID int64, data []byte, mime string) (UploadMeta, error) {
	return u.put(nil, userID, data, mime)
}

func (u *UploadStore) put(res *uploadReservation, userID int64, data []byte, mime string) (UploadMeta, error) {
	if len(data) == 0 || len(data) > maxUploadBytes {
		return UploadMeta{}, errors.New("upload must be between 1 byte and 5 MB")
	}
	var rb [16]byte
	if _, err := rand.Read(rb[:]); err != nil {
		return UploadMeta{}, err
	}
	id := "upl_" + hex.EncodeToString(rb[:])
	now := u.now()
	exp := now.Add(uploadTTL)

	u.mu.Lock()
	defer u.mu.Unlock()
	// Release the in-flight reservation atomically under the same lock so
	// total + reserved and per-user counts never double-count this upload.
	res.releaseLocked()
	u.pruneLocked(now)
	// Enforce per-user cap across stored + remaining in-flight uploads.
	allowedStored := max(0, maxUploadsPerUser-u.inflightByUser[userID]-1)
	u.trimUserLocked(userID, allowedStored)
	if !u.evictForLocked(int64(len(data))) {
		return UploadMeta{}, errUploadBufferFull
	}
	u.byID[id] = &uploadEntry{
		id:        id,
		userID:    userID,
		mime:      mime,
		data:      data,
		createdAt: now,
		expiresAt: exp,
	}
	u.order = append(u.order, id)
	u.total += int64(len(data))
	return UploadMeta{
		UploadID:  id,
		MIME:      mime,
		Bytes:     len(data),
		ExpiresAt: exp.UTC().Format(time.RFC3339),
	}, nil
}

func (u *UploadStore) removeOrderLocked(id string) {
	kept := u.order[:0]
	for _, eid := range u.order {
		if eid != id {
			kept = append(kept, eid)
		}
	}
	u.order = kept
}

// Consume atomically removes and returns the uploaded bytes if owned by userID
// and not expired.
func (u *UploadStore) Consume(userID int64, id string) ([]byte, string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := u.now()
	u.pruneLocked(now)
	e, ok := u.byID[id]
	if !ok || e.userID != userID {
		return nil, "", mcpErr(ErrCodeNotFound, "upload not found or expired", false, "Upload the image again via POST /mcp/uploads.", nil)
	}
	delete(u.byID, id)
	u.total -= int64(len(e.data))
	u.removeOrderLocked(id)
	return e.data, e.mime, nil
}

// UploadHandler serves POST /mcp/uploads behind the exact same Bearer verifier
// as /mcp. It requires the "sell" or "settings" scope (never "read"-only).
func (s *Server) UploadHandler(legacy string, anonymous bool) (http.Handler, error) {
	mw, err := s.BearerMiddleware(legacy, anonymous)
	if err != nil {
		return nil, err
	}
	store := s.uploads()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		info := mcpauth.TokenInfoFromContext(r.Context())
		uid, _, kind, err := parsePrincipal(info)
		if err != nil {
			writeUploadErr(w, http.StatusUnauthorized, ErrCodeUnauthenticated, "not signed in")
			return
		}
		if kind == ownerID {
			owner, oerr := s.acc.Owner(r.Context())
			if oerr != nil || owner == nil || !owner.IsActive() {
				writeUploadErr(w, http.StatusForbidden, ErrCodeAccountDisabled, "owner account unavailable")
				return
			}
			uid = owner.ID
		} else {
			u, uerr := s.acc.User(r.Context(), uid)
			if uerr != nil || u == nil || !u.IsActive() {
				writeUploadErr(w, http.StatusForbidden, ErrCodeAccountDisabled, "account unavailable")
				return
			}
		}
		if !hasScopeList(info.Scopes, accounts.ScopeSell) && !hasScopeList(info.Scopes, accounts.ScopeSettings) {
			writeUploadErr(w, http.StatusForbidden, ErrCodeInsufficientScope, "uploading images requires the sell or settings scope")
			return
		}

		// Always reserve the full max upload size and a per-user concurrency
		// slot up front; never trust Content-Length or let one user's slow
		// requests exhaust the global cap.
		res, rerr := store.Reserve(uid, maxUploadBytes)
		if rerr != nil {
			if errors.Is(rerr, errTooManyUserUploads) {
				writeUploadErr(w, http.StatusTooManyRequests, ErrCodeRateLimited, rerr.Error())
			} else {
				writeUploadErr(w, http.StatusServiceUnavailable, ErrCodeInternal, "upload buffer busy; try again shortly")
			}
			return
		}
		defer res.Release()

		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(uploadReadTimeout))
		defer func() { _ = rc.SetReadDeadline(time.Time{}) }()

		r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+64<<10)
		var data []byte
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		if strings.HasPrefix(ct, "multipart/form-data") {
			defer func() {
				if r.MultipartForm != nil {
					_ = r.MultipartForm.RemoveAll()
				}
			}()
			if err := r.ParseMultipartForm(maxUploadBytes + 64<<10); err != nil {
				if isReadTimeout(err) {
					writeUploadErr(w, http.StatusRequestTimeout, ErrCodeInvalidInput, "upload timed out while reading request body")
				} else {
					writeUploadErr(w, http.StatusBadRequest, ErrCodeInvalidInput, "upload is too large (5 MB at most) or malformed multipart")
				}
				return
			}
			f, _, err := r.FormFile("file")
			if err != nil {
				f, _, err = r.FormFile("qr")
			}
			if err != nil {
				writeUploadErr(w, http.StatusBadRequest, ErrCodeInvalidInput, "attach image as multipart field 'file'")
				return
			}
			defer f.Close()
			data, err = io.ReadAll(io.LimitReader(f, maxUploadBytes+1))
			if err != nil {
				if isReadTimeout(err) {
					writeUploadErr(w, http.StatusRequestTimeout, ErrCodeInvalidInput, "upload timed out while reading request body")
				} else {
					writeUploadErr(w, http.StatusBadRequest, ErrCodeInvalidInput, "could not read upload")
				}
				return
			}
		} else {
			var err error
			data, err = io.ReadAll(io.LimitReader(r.Body, maxUploadBytes+1))
			if err != nil {
				if isReadTimeout(err) {
					writeUploadErr(w, http.StatusRequestTimeout, ErrCodeInvalidInput, "upload timed out while reading request body")
				} else {
					writeUploadErr(w, http.StatusBadRequest, ErrCodeInvalidInput, "upload is too large (5 MB at most)")
				}
				return
			}
		}
		if err := upi.ValidateImage(data); err != nil {
			writeUploadErr(w, http.StatusBadRequest, ErrCodeQRInvalid, err.Error())
			return
		}
		_, format, _ := image.DecodeConfig(bytes.NewReader(data))
		mime := "image/png"
		if format == "jpeg" {
			mime = "image/jpeg"
		}
		meta, err := store.put(res, uid, data, mime)
		if err != nil {
			writeUploadErr(w, http.StatusServiceUnavailable, ErrCodeInternal, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(meta)
	})
	return mw(h), nil
}

func isReadTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

func writeUploadErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(errorEnvelope{Error: &MCPError{Code: code, Message: msg}})
}
