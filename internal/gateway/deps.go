// Package gateway implements the local OpenAI-compatible inference surface.
package gateway

import (
	"context"
	"time"

	"github.com/jeelo-byte/tamumux/internal/accounting"
	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/config"
	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/router"
	"github.com/jeelo-byte/tamumux/internal/vault"
)

type Options struct {
	Settings    config.Settings
	Store       Store
	Router      Router
	Accounting  Accounting
	Vault       vault.Store
	LocalKeyRef string
	Events      *ipc.EventBus
	Now         func() time.Time
}

// Store is the subset of persistent metadata used by inference. Only Vault
// supplies secret values.
type Store interface {
	GetRoutingPolicy() (api.RoutingPolicy, error)
	ListAccounts() ([]api.Account, error)
	ListCredentials() ([]api.Credential, error)
	GetAccount(string) (api.Account, error)
	GetCredential(string) (api.Credential, error)
	GetBucket(string) (api.BudgetBucket, error)
	FindEffectivePriceForBucket(string, api.BucketKey, time.Time) (*api.ModelPrice, error)
	GetSessionPin(string) (string, string, string, bool, error)
	CreateRequest(api.RequestRecord) error
	CompleteRequest(api.RequestRecord) error
	AppendAudit(api.AuditEvent) error
}

type ownerLister interface {
	ListOwners() ([]api.Owner, error)
}

type priceLister interface {
	ListModelPrices() ([]api.ModelPrice, error)
	ListCatalogPrices() ([]api.ModelPrice, error)
}

type Router interface {
	SelectAndReserve(context.Context, RouteRequest) (*Reservation, api.SimulateRouteResponse, error)
	Settle(context.Context, *Reservation, AttemptOutcome) error
	MarkCredentialInvalid(string, string) error
	MarkCredentialCooldown(string, time.Time, string) error
	MarkBucketExhausted(string, time.Time) error
	PinSession(string, string, string, string) error
}

// Aliases keep test doubles and the production engine on one wire contract.
type RouteRequest = router.RouteRequest
type Reservation = router.Reservation
type AttemptOutcome = router.AttemptOutcome

type Accounting interface {
	Estimate([]byte, bool) (int64, bool)
	ComputeCost(int64, int64, int64, int64, *api.ModelPrice) (*int64, api.CostProvenance)
	ResetAt(api.BudgetBucket, time.Time) time.Time
}

// AccountingFuncs adapts the standalone accounting functions for the daemon.
type AccountingFuncs struct {
	Chat, Responses func([]byte) (int64, bool)
	Cost            func(int64, int64, int64, int64, *api.ModelPrice) (*int64, api.CostProvenance)
	Window          func(time.Time, string, int, int, *time.Time) (time.Time, time.Time)
}

func (a AccountingFuncs) Estimate(body []byte, responses bool) (int64, bool) {
	f := a.Chat
	if responses {
		f = a.Responses
	}
	if f == nil {
		if responses {
			f = accounting.EstimateResponsesPayloadTokens
		} else {
			f = accounting.EstimateChatPayloadTokens
		}
	}
	return f(body)
}
func (a AccountingFuncs) ComputeCost(i, o, c, r int64, p *api.ModelPrice) (*int64, api.CostProvenance) {
	if a.Cost == nil {
		return accounting.ComputeCost(i, o, c, r, p)
	}
	return a.Cost(i, o, c, r, p)
}
func (a AccountingFuncs) ResetAt(b api.BudgetBucket, now time.Time) time.Time {
	if a.Window == nil {
		a.Window = accounting.WindowBounds
	}
	_, reset := a.Window(now, b.ResetTimezone, b.ResetHour, b.ResetMinute, b.ServerResetOverrideAt)
	return reset
}
