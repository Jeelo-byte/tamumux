package cli

import (
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

func (a *app) owners(args []string) error {
	op, args, err := subcommand("owners", args, "list", "add")
	if err != nil {
		return err
	}
	f := options("owners " + op)
	if op == "list" {
		if _, err := parse(f, args, 0, ""); err != nil {
			return err
		}
		owners, err := a.client.ListOwners(a.ctx)
		if err := a.control(err, api.ExitError); err != nil {
			return err
		}
		var lines []string
		for _, item := range owners {
			lines = append(lines, fmt.Sprintf("%s  %s  [%s]", item.ID, item.Name, item.Kind))
		}
		return a.emit(owners, nonemptyLines(lines, "No owners configured."))
	}
	var owner api.Owner
	kind := string(api.OwnerIndividual)
	f.StringVar(&kind, "kind", kind, "individual or org_pool")
	f.StringVar(&owner.InstitutionalApprovalRef, "approval-ref", "", "institutional approval reference")
	f.StringVar(&owner.Notes, "notes", "", "optional notes")
	pos, err := parse(f, args, 1, "NAME")
	if err != nil {
		return err
	}
	owner.Name = strings.TrimSpace(pos[0])
	if owner.Name == "" {
		return failure(api.ExitUsage, "owner name is required")
	}
	switch api.OwnerKind(kind) {
	case api.OwnerIndividual, api.OwnerOrgPool:
		owner.Kind = api.OwnerKind(kind)
	default:
		return failure(api.ExitUsage, "kind must be individual or org_pool")
	}
	result, err := a.client.CreateOwner(a.ctx, owner)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	return a.emit(result, fmt.Sprintf("Owner added: %s (%s)", result.Name, result.ID))
}

func (a *app) accounts(args []string) error {
	op, args, err := subcommand("accounts", args, "list", "add", "rename", "enable", "pause", "priority", "remove")
	if err != nil {
		return err
	}
	f := options("accounts " + op)
	yes := false
	count, usage := 1, "ID"
	switch op {
	case "list":
		count, usage = 0, ""
	case "add":
		return a.addAccount(f, args)
	case "rename":
		count, usage = 2, "ID NAME"
	case "priority":
		count, usage = 2, "ID NUMBER"
	case "remove":
		f.BoolVar(&yes, "yes", false, "confirm local removal")
	}
	pos, err := parse(f, args, count, usage)
	if err != nil {
		return err
	}
	var priority int
	if op == "priority" {
		priority, err = positiveOrZero(pos[1], "priority")
		if err != nil {
			return err
		}
	}
	if op == "rename" && strings.TrimSpace(pos[1]) == "" {
		return failure(api.ExitUsage, "account name is required")
	}
	if op == "remove" {
		if !yes {
			return failure(api.ExitUsage, "pass --yes to remove the local account and its keys; revoke upstream keys with their provider")
		}
		if err := a.control(a.client.DeleteAccount(a.ctx, pos[0]), api.ExitError); err != nil {
			return err
		}
		return a.emit(map[string]string{"removed": pos[0]}, "Local account removed. Upstream key revocation is handled by the provider.")
	}
	accounts, err := a.client.ListAccounts(a.ctx)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	if op == "list" {
		var lines []string
		for _, item := range accounts {
			lines = append(lines, fmt.Sprintf("%s  %s  %s  priority %d  [%s]", item.ID, item.Name, item.BudgetBucketID, item.Priority, enabledLabel(item.Enabled)))
		}
		return a.emit(accounts, nonemptyLines(lines, "No accounts. Add one with tamumux accounts add."))
	}
	for _, item := range accounts {
		if item.ID != pos[0] {
			continue
		}
		switch op {
		case "rename":
			item.Name = strings.TrimSpace(pos[1])
		case "enable":
			item.Enabled = true
		case "pause":
			item.Enabled = false
		case "priority":
			item.Priority = priority
		}
		result, err := a.client.UpsertAccount(a.ctx, item)
		if err := a.control(err, api.ExitError); err != nil {
			return err
		}
		return a.emit(result, "Account updated: "+result.Name)
	}
	return failure(api.ExitUsage, "unknown account ID %q", pos[0])
}

func (a *app) addAccount(f *flag.FlagSet, args []string) error {
	// The flags also support authorized OpenAI-compatible organizational providers.
	var item api.Account
	provider := string(api.ProviderTAMU)
	f.StringVar(&provider, "provider", provider, "tamu, openai_compatible or mock")
	f.StringVar(&item.OwnerID, "owner", "", "owner ID")
	f.StringVar(&item.BudgetBucketID, "bucket", "", "budget bucket ID")
	f.StringVar(&item.BaseURL, "base-url", "", "upstream origin")
	f.StringVar(&item.UpstreamPrefix, "prefix", "", "upstream API prefix")
	f.IntVar(&item.Priority, "priority", 1, "routing priority")
	f.IntVar(&item.Weight, "weight", 1, "routing weight")
	f.IntVar(&item.MaxConcurrency, "concurrency", 0, "maximum active requests")
	f.BoolVar(&item.SupportsResponses, "responses", false, "allow Responses API")
	f.BoolVar(&item.SupportsTools, "tools", false, "allow tool calls")
	f.BoolVar(&item.SupportsStreaming, "stream", true, "allow streamed responses")
	f.BoolVar(&item.FallbackEligible, "fallback-eligible", false, "allow opt-in fallback")
	pos, err := parse(f, args, 1, "NAME --bucket ID")
	if err != nil {
		return err
	}
	item.Name, item.ProviderType, item.Enabled = strings.TrimSpace(pos[0]), api.ProviderType(provider), true
	if item.Name == "" || item.BudgetBucketID == "" || item.Priority < 0 || item.Weight < 1 || item.MaxConcurrency < 0 {
		return failure(api.ExitUsage, "a name, bucket, positive weight and non-negative priority and concurrency are required")
	}
	switch item.ProviderType {
	case api.ProviderTAMU:
		if item.BaseURL == "" {
			item.BaseURL = "https://chat-api.tamu.ai"
		}
		if item.UpstreamPrefix == "" {
			item.UpstreamPrefix = "/openai"
		}
	case api.ProviderOpenAICompatible, api.ProviderMock:
		if item.UpstreamPrefix == "" {
			item.UpstreamPrefix = "/v1"
		}
	default:
		return failure(api.ExitUsage, "unknown provider type")
	}
	upstream, err := url.Parse(item.BaseURL)
	if err != nil || upstream.Hostname() == "" || (upstream.Scheme != "https" && upstream.Scheme != "http") ||
		upstream.User != nil || upstream.RawQuery != "" || upstream.Fragment != "" || (upstream.Path != "" && upstream.Path != "/") {
		return failure(api.ExitUsage, "--base-url must be an HTTP(S) origin without credentials, path, query or fragment")
	}
	if !strings.HasPrefix(item.UpstreamPrefix, "/") || strings.ContainsAny(item.UpstreamPrefix, "?#") || strings.HasPrefix(item.UpstreamPrefix, "//") {
		return failure(api.ExitUsage, "--prefix must be an absolute API path")
	}
	if item.OwnerID == "" {
		buckets, err := a.client.ListBuckets(a.ctx)
		if err := a.control(err, api.ExitError); err != nil {
			return err
		}
		for _, bucket := range buckets {
			if bucket.Bucket.ID == item.BudgetBucketID {
				item.OwnerID = bucket.Bucket.OwnerID
				break
			}
		}
		if item.OwnerID == "" {
			return failure(api.ExitUsage, "unknown bucket ID; see tamumux limits show")
		}
	}
	result, err := a.client.UpsertAccount(a.ctx, item)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	return a.emit(result, fmt.Sprintf("Account added: %s (%s)", result.Name, result.ID))
}

func (a *app) keys(args []string) error {
	op, args, err := subcommand("keys", args, "list", "add", "test", "replace", "prioritize", "disable", "enable", "remove", "local-copy", "rotate-local")
	if err != nil {
		return err
	}
	f := options("keys " + op)
	var yes, keyStdin bool
	priority := 1
	count, usage := 1, "ID"
	switch op {
	case "list", "local-copy":
		count, usage = 0, ""
	case "rotate-local":
		count, usage = 0, "--yes"
	case "add":
		count, usage = 2, "ACCOUNT ALIAS"
		f.IntVar(&priority, "priority", 1, "routing priority")
	case "prioritize":
		count, usage = 2, "ID NUMBER"
	}
	if op == "replace" || op == "add" {
		f.BoolVar(&keyStdin, "key-stdin", false, "read the upstream key from stdin")
	}
	if op == "remove" || op == "rotate-local" {
		f.BoolVar(&yes, "yes", false, "confirm local change")
	}
	pos, err := parse(f, args, count, usage)
	if err != nil {
		return err
	}
	switch op {
	case "local-copy":
		fmt.Fprintln(a.errOut, "Warning: the next output contains the local bearer key. Keep it private.")
		key, err := a.client.LocalKey(a.ctx)
		if err := a.control(err, api.ExitAuthVault); err != nil {
			return err
		}
		return a.emit(map[string]string{"local_key": key}, key)
	case "rotate-local":
		if !yes {
			return failure(api.ExitUsage, "pass --yes to rotate the local bearer key; update connected clients afterwards")
		}
		_, err := a.client.RotateLocalKey(a.ctx)
		if err := a.control(err, api.ExitAuthVault); err != nil {
			return err
		}
		return a.emit(map[string]bool{"rotated": true}, "Local bearer key rotated. Fetch it with tamumux keys local-copy and update your clients.")
	case "test":
		result, err := a.client.TestCredential(a.ctx, pos[0])
		if err != nil && strings.Contains(strings.ToLower(err.Error()), "credential not found") {
			if creds, lerr := a.client.ListCredentials(a.ctx); lerr == nil {
				var matches []api.Credential
				for _, item := range creds {
					if strings.EqualFold(item.Alias, pos[0]) {
						matches = append(matches, item)
					}
				}
				if len(matches) == 1 {
					result, err = a.client.TestCredential(a.ctx, matches[0].ID)
				} else if len(matches) > 1 {
					ids := make([]string, 0, len(matches))
					for _, m := range matches {
						ids = append(ids, m.ID)
					}
					return failure(api.ExitUsage, "multiple credentials share alias %q; specify one of: %s", pos[0], strings.Join(ids, ", "))
				}
			}
		}
		if err := a.control(err, api.ExitAuthVault); err != nil {
			return err
		}
		result.Error = api.RedactSecrets(result.Error)
		text := fmt.Sprintf("Credential test passed (%d models, %d ms).", result.ModelsCount, result.LatencyMs)
		if !result.OK {
			text = fmt.Sprintf("Credential test failed (HTTP %d).", result.HTTPStatus)
		}
		if err := a.emit(result, text); err != nil {
			return err
		}
		if !result.OK {
			if result.HTTPStatus == 401 || result.HTTPStatus == 403 || result.HTTPStatus == 0 {
				return failure(api.ExitAuthVault, "credential could not authenticate")
			}
			return failure(api.ExitRouteFailed, "upstream credential test failed")
		}
		return nil
	case "remove":
		if !yes {
			return failure(api.ExitUsage, "pass --yes to remove the local key; revoke it upstream with its provider")
		}
		if err := a.control(a.client.DeleteCredential(a.ctx, pos[0]), api.ExitAuthVault); err != nil {
			return err
		}
		return a.emit(map[string]string{"removed": pos[0]}, "Local key removed. Upstream key revocation is handled by the provider.")
	case "add":
		if strings.TrimSpace(pos[0]) == "" || strings.TrimSpace(pos[1]) == "" || priority < 0 {
			return failure(api.ExitUsage, "account ID, key alias and non-negative priority are required")
		}
		request := ipc.UpsertCredentialRequest{AccountID: pos[0], Alias: pos[1], Enabled: true, Priority: priority}
		return a.saveCredential(request, true, keyStdin)
	case "prioritize":
		priority, err = positiveOrZero(pos[1], "priority")
		if err != nil {
			return err
		}
	}
	keys, err := a.client.ListCredentials(a.ctx)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	if op == "list" {
		var lines []string
		for i := range keys {
			keys[i].VaultRef = ""
			item := keys[i]
			lines = append(lines, fmt.Sprintf("%s  %s  %s  [%s]  priority %d", item.ID, item.AccountID, item.Alias, strings.ToUpper(string(item.State)), item.Priority))
		}
		return a.emit(keys, nonemptyLines(lines, "No keys. Add one with tamumux keys add."))
	}
	for _, item := range keys {
		if item.ID != pos[0] {
			continue
		}
		req := ipc.UpsertCredentialRequest{ID: item.ID, AccountID: item.AccountID, Alias: item.Alias, Enabled: item.Enabled, Priority: item.Priority}
		switch op {
		case "prioritize":
			req.Priority = priority
		case "disable":
			req.Enabled = false
		case "enable":
			req.Enabled = true
		}
		return a.saveCredential(req, op == "replace", keyStdin)
	}
	return failure(api.ExitUsage, "unknown credential ID %q", pos[0])
}

func (a *app) saveCredential(req ipc.UpsertCredentialRequest, withSecret, stdin bool) error {
	if withSecret {
		secret, err := a.readSecret(stdin)
		if err != nil {
			return err
		}
		req.Secret = secret
	}
	stored, err := a.client.UpsertCredential(a.ctx, req)
	if err != nil {
		err = fmt.Errorf("%s", api.RedactSecrets(err.Error(), req.Secret))
	}
	if err := a.control(err, api.ExitAuthVault); err != nil {
		return err
	}
	stored.VaultRef = ""
	stored.LastErrorCode = api.RedactSecrets(stored.LastErrorCode, req.Secret)
	return a.emit(stored, fmt.Sprintf("Local credential saved: %s (%s)", stored.Alias, stored.ID))
}

const maxSecretBytes = 64 << 10

func (a *app) readSecret(stdin bool) (string, error) {
	var data []byte
	var err error
	if stdin {
		data, err = io.ReadAll(io.LimitReader(a.in, maxSecretBytes+1))
	} else if terminal(a.in) {
		fmt.Fprint(a.errOut, "Upstream key (input hidden): ")
		data, err = term.ReadPassword(int(a.in.(*os.File).Fd()))
		fmt.Fprintln(a.errOut)
	} else {
		return "", failure(api.ExitUsage, "upstream key input requires a terminal or explicit --key-stdin")
	}
	defer clear(data)
	if err != nil {
		return "", failure(api.ExitAuthVault, "could not read upstream key")
	}
	secret := strings.TrimRight(string(data), "\r\n")
	if len(secret) == 0 || len(data) > maxSecretBytes || strings.IndexFunc(secret, func(r rune) bool { return r <= ' ' || r == 127 }) >= 0 {
		return "", failure(api.ExitUsage, "supply one nonempty key without whitespace")
	}
	return secret, nil
}

func positiveOrZero(value, label string) (int, error) {
	number, err := strconv.Atoi(value)
	if err != nil || number < 0 {
		return 0, failure(api.ExitUsage, "%s must be a non-negative integer", label)
	}
	return number, nil
}

func enabledLabel(enabled bool) string {
	if enabled {
		return "ACTIVE"
	}
	return "PAUSED"
}

func nonemptyLines(lines []string, fallback string) string {
	if len(lines) == 0 {
		return fallback
	}
	return strings.Join(lines, "\n")
}
