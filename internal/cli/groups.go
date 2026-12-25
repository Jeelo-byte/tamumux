package cli

import (
	"flag"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/ipc"
)

const defaultGroupID = "default"

func (a *app) groups(args []string) error {
	op, args, err := subcommand("groups", args, "list", "add", "rename", "remove", "add-key", "set-active", "local-key", "rotate-key", "limits")
	if err != nil {
		return err
	}
	f := options("groups " + op)
	var yes, keyStdin, testAfter bool
	count, usage := 1, "ID"
	switch op {
	case "list":
		count, usage = 0, ""
	case "add":
		usage = "NAME"
	case "rename":
		count, usage = 2, "ID NAME"
	case "add-key":
		count, usage = 2, "GROUP_ID ALIAS"
		f.BoolVar(&keyStdin, "key-stdin", false, "read the upstream key from stdin")
		f.BoolVar(&testAfter, "test", false, "test the credential after saving")
	case "set-active":
		count, usage = 2, "GROUP_ID CRED_ID"
	case "local-key":
		usage = "GROUP_ID"
	case "remove", "rotate-key":
		usage = "GROUP_ID --yes"
		f.BoolVar(&yes, "yes", false, "confirm local change")
	case "limits":
		usage = "GROUP_ID"
	}
	var commercial, hosted, warn, hardCap string
	if op == "limits" {
		f.StringVar(&commercial, "commercial", "", "commercial daily limit in USD")
		f.StringVar(&hosted, "hosted", "", "hosted daily limit in USD")
		f.StringVar(&warn, "warn", "", "warning threshold percentage (0-100)")
		f.StringVar(&hardCap, "hard-cap", "", "hard cap: true or false")
	}
	pos, err := parse(f, args, count, usage)
	if err != nil {
		return err
	}
	switch op {
	case "list":
		return a.listGroups()
	case "add":
		return a.addGroup(pos[0])
	case "rename":
		return a.renameGroup(pos[0], pos[1])
	case "remove":
		return a.removeGroup(pos[0], yes)
	case "add-key":
		return a.addGroupKey(pos[0], pos[1], keyStdin, testAfter)
	case "set-active":
		return a.setGroupActiveKey(pos[0], pos[1])
	case "local-key":
		return a.revealGroupLocalKey(pos[0])
	case "rotate-key":
		return a.rotateGroupLocalKey(pos[0], yes)
	case "limits":
		return a.updateGroupLimits(pos[0], f, commercial, hosted, warn, hardCap)
	default:
		return failure(api.ExitUsage, "usage: tamumux groups <list|add|rename|remove|add-key|set-active|local-key|rotate-key|limits>")
	}
}

func (a *app) listGroups() error {
	groups, err := a.client.ListGroups(a.ctx)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	if groups == nil {
		groups = []api.PoolGroupSummary{}
	}
	var lines []string
	for _, group := range groups {
		lines = append(lines, formatGroupLine(group))
	}
	return a.emit(groups, nonemptyLines(lines, "No groups configured."))
}

func formatGroupLine(group api.PoolGroupSummary) string {
	mode := "[AUTO-POOLING]"
	if !group.PoolingEnabled {
		mode = "[ACTIVE:" + activeGroupAlias(group) + "]"
	}
	masked := group.LocalKeyMasked
	if masked == "" {
		masked = "none"
	}
	return fmt.Sprintf("%s  %s  %s  %d keys  Commercial %s/%s  Hosted %s/%s  LocalKey %s",
		group.Owner.ID, group.Owner.Name, mode, len(group.Keys),
		api.FormatMicroUSD(group.Commercial.ObservedSpendMicroUSD), api.FormatMicroUSD(group.Commercial.DailyLimitMicroUSD),
		api.FormatMicroUSD(group.Hosted.ObservedSpendMicroUSD), api.FormatMicroUSD(group.Hosted.DailyLimitMicroUSD),
		masked)
}

func activeGroupAlias(group api.PoolGroupSummary) string {
	for _, key := range group.Keys {
		if key.IsActive || (group.ActiveCredentialID != "" && key.Credential.ID == group.ActiveCredentialID) {
			if key.Credential.Alias != "" {
				return key.Credential.Alias
			}
			return key.Credential.ID
		}
	}
	if group.ActiveCredentialID != "" {
		return group.ActiveCredentialID
	}
	return "none"
}

func (a *app) addGroup(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return failure(api.ExitUsage, "group name is required")
	}
	result, err := a.client.SaveGroup(a.ctx, api.Owner{Name: name, Kind: api.OwnerIndividual})
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	hint := result.LocalKeyMasked
	if hint == "" {
		hint = "fetch with tamumux groups local-key " + result.Owner.ID
	}
	return a.emit(result, fmt.Sprintf("Group added: %s (%s)\nLocal key: %s", result.Owner.Name, result.Owner.ID, hint))
}

func (a *app) renameGroup(id, name string) error {
	name = strings.TrimSpace(name)
	if strings.TrimSpace(id) == "" || name == "" {
		return failure(api.ExitUsage, "group ID and name are required")
	}
	owner, err := a.loadGroupOwner(id)
	if err != nil {
		return err
	}
	owner.Name = name
	result, err := a.client.SaveGroup(a.ctx, owner)
	if err := a.control(err, api.ExitError); err != nil {
		return err
	}
	return a.emit(result, "Group renamed: "+result.Owner.Name+" ("+result.Owner.ID+")")
}

func (a *app) loadGroupOwner(id string) (api.Owner, error) {
	groups, err := a.client.ListGroups(a.ctx)
	if err := a.control(err, api.ExitError); err != nil {
		return api.Owner{}, err
	}
	for _, group := range groups {
		if group.Owner.ID == id {
			return group.Owner, nil
		}
	}
	owners, err := a.client.ListOwners(a.ctx)
	if err := a.control(err, api.ExitError); err != nil {
		return api.Owner{}, err
	}
	for _, owner := range owners {
		if owner.ID == id {
			return owner, nil
		}
	}
	return api.Owner{}, failure(api.ExitUsage, "unknown group ID %q", id)
}

func (a *app) loadGroup(id string) (api.PoolGroupSummary, error) {
	groups, err := a.client.ListGroups(a.ctx)
	if err := a.control(err, api.ExitError); err != nil {
		return api.PoolGroupSummary{}, err
	}
	for _, group := range groups {
		if group.Owner.ID == id {
			return group, nil
		}
	}
	return api.PoolGroupSummary{}, failure(api.ExitUsage, "unknown group ID %q", id)
}

func (a *app) removeGroup(id string, yes bool) error {
	if !yes {
		return failure(api.ExitUsage, "pass --yes to remove the local group, its accounts, and its keys; revoke upstream keys with their provider")
	}
	if id == defaultGroupID {
		return failure(api.ExitUsage, "the default group cannot be deleted")
	}
	if err := a.control(a.client.DeleteGroup(a.ctx, id), api.ExitError); err != nil {
		return err
	}
	return a.emit(map[string]string{"removed": id}, "Local group removed. Upstream key revocation is handled by the provider.")
}

func (a *app) addGroupKey(groupID, alias string, keyStdin, testAfter bool) error {
	groupID, alias = strings.TrimSpace(groupID), strings.TrimSpace(alias)
	if groupID == "" || alias == "" {
		return failure(api.ExitUsage, "group ID and key alias are required")
	}
	secret, err := a.readSecret(keyStdin)
	if err != nil {
		return err
	}
	result, err := a.client.AddGroupKey(a.ctx, groupID, ipc.AddGroupKeyRequest{Alias: alias, Secret: secret, TestAfter: testAfter})
	if err != nil {
		err = fmt.Errorf("%s", api.RedactSecrets(err.Error(), secret))
	}
	if err := a.control(err, api.ExitAuthVault); err != nil {
		return err
	}
	result.Credential.VaultRef = ""
	result.Credential.LastErrorCode = api.RedactSecrets(result.Credential.LastErrorCode, secret)
	if result.Test != nil {
		result.Test.Error = api.RedactSecrets(result.Test.Error, secret)
	}
	human := fmt.Sprintf("Group key saved: %s (%s)\nCommercial bucket: %s (%s)\nHosted bucket: %s (%s)",
		result.Credential.Alias, result.Credential.ID,
		result.Commercial.ID, api.FormatMicroUSD(result.Commercial.DailyLimitMicroUSD),
		result.Hosted.ID, api.FormatMicroUSD(result.Hosted.DailyLimitMicroUSD))
	if testAfter && result.Test != nil {
		if result.Test.OK {
			human += fmt.Sprintf("\nCredential test passed (%d models, %d ms).", result.Test.ModelsCount, result.Test.LatencyMs)
		} else {
			human += fmt.Sprintf("\nCredential test failed (HTTP %d).", result.Test.HTTPStatus)
		}
	}
	if err := a.emit(result, human); err != nil {
		return err
	}
	if testAfter && result.Test != nil && !result.Test.OK {
		if result.Test.HTTPStatus == 401 || result.Test.HTTPStatus == 403 || result.Test.HTTPStatus == 0 {
			return failure(api.ExitAuthVault, "credential could not authenticate")
		}
		return failure(api.ExitRouteFailed, "upstream credential test failed")
	}
	return nil
}

func (a *app) setGroupActiveKey(groupID, credRef string) error {
	groupID, credRef = strings.TrimSpace(groupID), strings.TrimSpace(credRef)
	if groupID == "" || credRef == "" {
		return failure(api.ExitUsage, "group ID and credential ID are required")
	}
	group, err := a.loadGroup(groupID)
	if err != nil {
		return err
	}
	credID, err := resolveGroupCredential(group, credRef)
	if err != nil {
		return err
	}
	if err := a.control(a.client.SetGroupActiveKey(a.ctx, groupID, credID), api.ExitError); err != nil {
		return err
	}
	return a.emit(map[string]string{"group_id": groupID, "credential_id": credID},
		fmt.Sprintf("Active key for group %s set to %s.", groupID, credID))
}

func resolveGroupCredential(group api.PoolGroupSummary, ref string) (string, error) {
	for _, key := range group.Keys {
		if key.Credential.ID == ref {
			return key.Credential.ID, nil
		}
	}
	var matches []string
	for _, key := range group.Keys {
		if strings.EqualFold(key.Credential.Alias, ref) {
			matches = append(matches, key.Credential.ID)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return ref, nil
	default:
		return "", failure(api.ExitUsage, "multiple credentials share alias %q in group %s; specify one of: %s",
			ref, group.Owner.ID, strings.Join(matches, ", "))
	}
}

func (a *app) revealGroupLocalKey(groupID string) error {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return failure(api.ExitUsage, "group ID is required")
	}
	fmt.Fprintf(a.errOut, "Warning: the next output contains the local bearer key for group %s. Keep it private.\n", groupID)
	key, err := a.client.GroupLocalKey(a.ctx, groupID)
	if err := a.control(err, api.ExitAuthVault); err != nil {
		return err
	}
	return a.emit(map[string]string{"group_id": groupID, "local_key": key}, key)
}

func (a *app) rotateGroupLocalKey(groupID string, yes bool) error {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return failure(api.ExitUsage, "group ID is required")
	}
	if !yes {
		return failure(api.ExitUsage, "pass --yes to rotate the group local bearer key; update connected clients afterwards")
	}
	if _, err := a.client.RotateGroupLocalKey(a.ctx, groupID); err != nil {
		return a.control(err, api.ExitAuthVault)
	}
	return a.emit(map[string]any{"rotated": true, "group_id": groupID},
		"Group local bearer key rotated. Fetch it with tamumux groups local-key "+groupID+" and update your clients.")
}

func (a *app) updateGroupLimits(groupID string, f *flag.FlagSet, commercial, hosted, warn, hardCap string) error {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return failure(api.ExitUsage, "group ID is required")
	}
	if f.NFlag() == 0 {
		return failure(api.ExitUsage, "groups limits requires at least one of --commercial, --hosted, --warn, or --hard-cap")
	}
	var req ipc.GroupLimitsUpdate
	if commercial != "" {
		micro, err := parseUSDToMicro(commercial, "--commercial")
		if err != nil {
			return err
		}
		req.CommercialDailyLimitMicroUSD = &micro
	}
	if hosted != "" {
		micro, err := parseUSDToMicro(hosted, "--hosted")
		if err != nil {
			return err
		}
		req.HostedDailyLimitMicroUSD = &micro
	}
	if warn != "" {
		pct, err := strconv.Atoi(strings.TrimSpace(warn))
		if err != nil || pct < 0 || pct > 100 {
			return failure(api.ExitUsage, "--warn must be an integer from 0 to 100")
		}
		req.WarnThresholdPct = &pct
	}
	if hardCap != "" {
		enabled, err := strconv.ParseBool(strings.TrimSpace(hardCap))
		if err != nil {
			return failure(api.ExitUsage, "--hard-cap must be true or false")
		}
		req.HardCapEnabled = &enabled
	}
	if err := a.control(a.client.UpdateGroupLimits(a.ctx, groupID, req), api.ExitError); err != nil {
		return err
	}
	return a.emit(map[string]any{"group_id": groupID, "updated": true}, "Group limits updated: "+groupID)
}

func parseUSDToMicro(raw, label string) (int64, error) {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "$"))
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
		return 0, failure(api.ExitUsage, "%s must be a non-negative dollar amount", label)
	}
	return int64(math.Round(n * 1_000_000)), nil
}
