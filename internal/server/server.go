// Package server is the module's main process over HTTP: health, the MCP tools and the hub's /hub/v1 endpoints
// (status, setup, delete, the outbox and its results, the tab and its form, the usage). Every door but health
// checks the hub's signed token before anything is routed (family-hub docs/CONTRACT.md).
package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/devXpro/family-hub/pkg/contract"
	"github.com/devXpro/family-hub/pkg/contract/outbox"

	"github.com/devXpro/reminders/internal/core"
)

// maxPerson bounds a person id in the path.
const maxPerson = 256

// maxHubBody bounds the bodies of a result and of a tab action.
const maxHubBody = 8 << 10

// maxFormBody bounds the body of a form: two values of at most contract.FormMaxValueBytes each, escaped.
const maxFormBody = 64 << 10

// Config is what the handler needs.
type Config struct {
	Service  *core.Service
	Verifier *contract.Verifier
	Log      *slog.Logger
	Version  string
	// OutboxPoll is how often a held GET /hub/v1/outbox looks at the outbox; 0: outbox.DefaultPoll.
	OutboxPoll time.Duration
}

type server struct {
	svc     *core.Service
	log     *slog.Logger
	version string
	limit   *limiter
}

// New returns the module's HTTP handler.
func New(cfg Config) http.Handler {
	s := &server{svc: cfg.Service, log: cfg.Log, version: cfg.Version, limit: newLimiter(cfg.Service.Now)}
	if s.log == nil {
		s.log = slog.Default()
	}
	v := cfg.Verifier
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)

	// Stateless: a tool runs with the context of its own request, so its caller is that request's identity. One
	// server serves every request.
	tools := s.mcpServer()
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return tools },
		&mcp.StreamableHTTPOptions{Stateless: true})
	mux.Handle("/mcp", v.Middleware(contract.ScopeMCP)(s.limited(s.seen(mcpHandler))))

	mux.Handle("GET "+contract.PathStatus, v.Middleware(contract.ScopeStatus)(http.HandlerFunc(s.hubStatus)))
	setup := v.Middleware(contract.ScopeSetup)(http.HandlerFunc(s.setup))
	mux.Handle("GET "+contract.PathSetup, setup)
	mux.Handle("PUT "+contract.PathSetup, setup)
	mux.Handle("DELETE "+contract.PathAccount, v.Middleware(contract.ScopeDelete)(http.HandlerFunc(s.deleteAccount)))
	mux.Handle("DELETE "+contract.PathPerson, v.Middleware(contract.ScopeDelete)(http.HandlerFunc(s.deletePerson)))

	// The worker writes the rings and this process the links; the hub reads them all here.
	(&outbox.Handler{Store: s.svc.Outbox(), Poll: cfg.OutboxPoll}).Register(mux, v)
	mux.Handle("POST "+contract.PathNotifyResult, v.Middleware(contract.ScopeNotify)(http.HandlerFunc(s.result)))
	tab := func(h http.HandlerFunc) http.Handler { return v.Middleware(contract.ScopeTab)(s.limited(s.seen(h))) }
	mux.Handle("GET "+contract.PathTab, tab(s.tab))
	mux.Handle("GET "+contract.PathTabPage, tab(s.tabPage))
	mux.Handle("POST "+contract.PathTabAction, tab(s.tabAction))
	form := func(h http.HandlerFunc) http.Handler { return v.Middleware(contract.ScopeForm)(s.limited(s.seen(h))) }
	mux.Handle("GET "+contract.PathForm, form(s.form))
	mux.Handle("POST "+contract.PathForm, form(s.formSubmit))
	mux.Handle("GET "+contract.PathUsage, v.Middleware(contract.ScopeUsage)(http.HandlerFunc(s.usage)))
	return mux
}

// usage: the bytes kept for each account and for no one, for the hub's resources page (sizes only).
func (s *server) usage(w http.ResponseWriter, r *http.Request) {
	u, err := s.svc.Usage(r.Context())
	if err != nil {
		s.log.Error("the usage could not be measured", "err", err)
		writeJSON(w, http.StatusInternalServerError, hubError{Error: "internal", Message: "the usage could not be measured"})
		return
	}
	writeJSON(w, http.StatusOK, u)
}

// seen records the person of a verified identity (MCP and the tab) as a known person of the account, under the
// name the hub signed, before the request is served: others of the family may then make reminders for them. A
// failure to record is logged and does not refuse the request.
func (s *server) seen(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, ok := contract.ClaimsFromContext(r.Context()); ok && c.Account != "" && c.Subject != "" {
			if err := s.svc.See(r.Context(), core.Caller{Acc: c.Account, Sub: c.Subject}, c.Name); err != nil {
				s.log.Warn("a person could not be recorded as known", "err", err)
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.svc.Healthy(ctx); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	_, _ = w.Write([]byte("ok"))
}

func (s *server) hubStatus(w http.ResponseWriter, r *http.Request) {
	st := contract.Status{Configured: true, Healthy: true}
	if err := s.svc.Healthy(r.Context()); err != nil {
		st.Healthy, st.Detail = false, "the database does not answer"
	}
	writeJSON(w, http.StatusOK, st)
}

// setup: the module has no setup fields. A PUT with values names keys that do not exist: 400.
func (s *server) setup(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPut {
		var req contract.SetupRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil || len(req.Values) > 0 {
			writeJSON(w, http.StatusBadRequest, hubError{Error: "invalid", Message: "this module has no setup fields"})
			return
		}
	}
	writeJSON(w, http.StatusOK, contract.SetupState{Fields: map[string]bool{}, Configured: true})
}

func (s *server) deleteAccount(w http.ResponseWriter, r *http.Request) {
	c, _ := contract.ClaimsFromContext(r.Context())
	if err := s.svc.DeleteAccount(r.Context(), c.Account); err != nil {
		s.log.Error("an account could not be deleted", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	s.log.Info("account deleted")
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) deletePerson(w http.ResponseWriter, r *http.Request) {
	c, _ := contract.ClaimsFromContext(r.Context())
	person := r.PathValue("person")
	// The hub names the person being erased in sub too (family-hub docs/CONTRACT.md, "Person delete").
	if person == "" || len(person) > maxPerson || !utf8.ValidString(person) || person != c.Subject {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if err := s.svc.DeletePerson(r.Context(), c.Account, person); err != nil {
		s.log.Error("a person could not be deleted", "err", err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	s.log.Info("person deleted")
	w.WriteHeader(http.StatusNoContent)
}

// result takes the hub's result of an item of the outbox: 204, also for an id the module does not know. A result
// that came before the module recorded its ring gets 503, and the hub sends it again.
func (s *server) result(w http.ResponseWriter, r *http.Request) {
	var res contract.NotifyResult
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxHubBody)).Decode(&res); err != nil {
		writeJSON(w, http.StatusBadRequest, hubError{Error: "invalid", Message: "the body is not a result"})
		return
	}
	err := s.svc.Result(r.Context(), caller(r), res)
	switch {
	case errors.Is(err, core.ErrNotYet):
		writeJSON(w, http.StatusServiceUnavailable, hubError{Error: "not_yet", Message: "the ring is not recorded yet; send it again"})
	case err != nil:
		s.log.Error("a result could not be taken", "err", err)
		writeJSON(w, http.StatusInternalServerError, hubError{Error: "internal", Message: "the result could not be taken"})
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// tab answers the person's tab in the language of Accept-Language.
func (s *server) tab(w http.ResponseWriter, r *http.Request) {
	doc, err := s.svc.Tab(r.Context(), caller(r), r.Header.Get("Accept-Language"))
	if err != nil {
		s.log.Error("a tab could not be made", "err", err)
		writeJSON(w, http.StatusInternalServerError, hubError{Error: "internal", Message: "the tab could not be made"})
		return
	}
	writeJSON(w, http.StatusOK, doc)
}

// tabPage answers the page of a row of the person's tab, or 404 gone when the row is gone for them.
func (s *server) tabPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, err := s.svc.Page(r.Context(), caller(r), r.Header.Get("Accept-Language"), q.Get("section"), q.Get("row"))
	var refusal *core.TabRefusal
	switch {
	case errors.As(err, &refusal):
		writeJSON(w, refusal.Status, hubError{Error: refusal.Code, Message: refusal.Message})
	case err != nil:
		s.log.Error("a page could not be made", "err", err)
		writeJSON(w, http.StatusInternalServerError, hubError{Error: "internal", Message: "the page could not be made"})
	default:
		writeJSON(w, http.StatusOK, page)
	}
}

// tabAction runs an action of a row of the person's tab: 200 with the tab as it is now, or a 4xx with a sentence
// the hub shows.
func (s *server) tabAction(w http.ResponseWriter, r *http.Request) {
	var req contract.TabActionRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxHubBody)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, hubError{Error: "invalid", Message: "The request is not a tab action."})
		return
	}
	res, err := s.svc.TabAction(r.Context(), caller(r), r.Header.Get("Accept-Language"), req)
	var refusal *core.TabRefusal
	switch {
	case errors.As(err, &refusal):
		writeJSON(w, refusal.Status, hubError{Error: refusal.Code, Message: refusal.Message})
	case err != nil:
		s.log.Error("a tab action failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, hubError{Error: "internal", Message: "the action could not be run"})
	default:
		writeJSON(w, http.StatusOK, res)
	}
}

// form answers what a form needs now. The action that opened it is in the query: section, row and action.
func (s *server) form(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	st, err := s.svc.Form(r.Context(), caller(r), r.Header.Get("Accept-Language"), r.PathValue("form"),
		contract.TabActionRequest{Section: q.Get("section"), Row: q.Get("row"), Action: q.Get("action")})
	if !s.formFailed(w, err, "a form could not be read") {
		writeJSON(w, http.StatusOK, st)
	}
}

// formSubmit takes the values of a form: 200 with the tab as it is now, or a 4xx with a sentence the hub shows and,
// when it is about one field, its key.
func (s *server) formSubmit(w http.ResponseWriter, r *http.Request) {
	var req contract.FormRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFormBody)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, hubError{Error: "invalid", Message: "The request is not a form."})
		return
	}
	res, err := s.svc.FormSubmit(r.Context(), caller(r), r.Header.Get("Accept-Language"), r.PathValue("form"), req)
	if !s.formFailed(w, err, "a form could not be submitted") {
		writeJSON(w, http.StatusOK, res)
	}
}

// formFailed answers err, if there is one: a refusal as a contract.FormRefusal, anything else as an internal error
// (nothing of the values is logged).
func (s *server) formFailed(w http.ResponseWriter, err error, what string) bool {
	var refusal *core.FormRefusal
	switch {
	case err == nil:
		return false
	case errors.As(err, &refusal):
		writeJSON(w, refusal.Status, contract.FormRefusal{Error: refusal.Code, Message: refusal.Message, Field: refusal.Field})
	default:
		s.log.Error(what, "err", err)
		writeJSON(w, http.StatusInternalServerError, hubError{Error: "internal", Message: "The form could not be handled."})
	}
	return true
}

// caller is the person of the request's verified identity.
func caller(r *http.Request) core.Caller {
	c, _ := contract.ClaimsFromContext(r.Context())
	return core.Caller{Acc: c.Account, Sub: c.Subject}
}

// hubError is the error body of the /hub/v1 endpoints.
type hubError struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
