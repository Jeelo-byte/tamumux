package main

import (
	"context"
	"strings"
	"testing"

	"github.com/jeelo-byte/tamumux/internal/api"
	"github.com/jeelo-byte/tamumux/internal/ipc"
	"github.com/jeelo-byte/tamumux/internal/store"
)

func TestGroupControlLifecycle(t *testing.T) {
	t.Setenv("TAMUMUX_HOME", t.TempDir())
	t.Setenv("TAMUMUX_VAULT", "file")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d, err := StartDaemon(ctx, DaemonOptions{Profile: "groups-lifecycle", EphemeralPort: true})
	if err != nil {
		t.Fatalf("StartDaemon: %v", err)
	}
	defer func() { _ = d.Shutdown(context.Background(), true) }()

	client := ipc.NewClient(d.Paths())

	groups, err := client.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups: %v", err)
	}
	if len(groups) != 1 || groups[0].Owner.ID != store.DefaultOwnerID {
		t.Fatalf("expected Default group, got %+v", groups)
	}
	def := groups[0]
	if !def.HasLocalKey || def.LocalKeyMasked == "" {
		t.Fatalf("expected masked local key on Default: %+v", def)
	}
	if !strings.Contains(def.LocalKeyMasked, "tmx_local_••••••••") {
		t.Fatalf("masked key format: %q", def.LocalKeyMasked)
	}
	defaultKey, err := client.GroupLocalKey(ctx, store.DefaultOwnerID)
	if err != nil {
		t.Fatalf("GroupLocalKey default: %v", err)
	}
	if strings.Contains(def.LocalKeyMasked, defaultKey) {
		t.Fatalf("ListGroups leaked the full local key")
	}
	if def.Commercial.DailyLimitMicroUSD != 20_000_000 || def.Hosted.DailyLimitMicroUSD != 100_000_000 {
		t.Fatalf("Default pool defaults: comm=%d hosted=%d", def.Commercial.DailyLimitMicroUSD, def.Hosted.DailyLimitMicroUSD)
	}

	created, err := client.SaveGroup(ctx, api.Owner{Name: "Lab"})
	if err != nil {
		t.Fatalf("SaveGroup: %v", err)
	}
	if created.Owner.ID == "" || created.Owner.ID == store.DefaultOwnerID {
		t.Fatalf("SaveGroup id: %+v", created.Owner)
	}
	if !created.HasLocalKey || created.LocalKeyMasked == "" {
		t.Fatalf("new group missing masked local key: %+v", created)
	}
	labKey, err := client.GroupLocalKey(ctx, created.Owner.ID)
	if err != nil {
		t.Fatalf("GroupLocalKey lab: %v", err)
	}
	if labKey == "" || labKey == defaultKey {
		t.Fatalf("expected distinct group local key, default=%q lab=%q", defaultKey, labKey)
	}

	added, err := client.AddGroupKey(ctx, created.Owner.ID, ipc.AddGroupKeyRequest{
		Secret: "sk-tamu-group-key-secret-7788",
	})
	if err != nil {
		t.Fatalf("AddGroupKey: %v", err)
	}
	if added.Credential.ID == "" || added.Credential.Alias != "tamu-primary" {
		t.Fatalf("AddGroupKey credential: %+v", added.Credential)
	}
	if added.Commercial.DailyLimitMicroUSD != 20_000_000 || added.Hosted.DailyLimitMicroUSD != 100_000_000 {
		t.Fatalf("dedicated buckets: %+v / %+v", added.Commercial, added.Hosted)
	}
	if added.Credential.CommercialBucketID != added.Commercial.ID || added.Credential.HostedBucketID != added.Hosted.ID {
		t.Fatalf("credential bucket links: %+v", added.Credential)
	}

	groups, err = client.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups after add: %v", err)
	}
	var lab api.PoolGroupSummary
	for _, g := range groups {
		if g.Owner.ID == created.Owner.ID {
			lab = g
		}
	}
	if len(lab.Keys) != 1 || lab.Keys[0].Credential.ID != added.Credential.ID {
		t.Fatalf("expected one group key, got %+v", lab.Keys)
	}

	if err := client.SetGroupActiveKey(ctx, created.Owner.ID, added.Credential.ID); err != nil {
		t.Fatalf("SetGroupActiveKey: %v", err)
	}
	groups, err = client.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups after active key: %v", err)
	}
	for _, g := range groups {
		if g.Owner.ID == created.Owner.ID {
			if g.ActiveCredentialID != added.Credential.ID {
				t.Fatalf("active credential = %q", g.ActiveCredentialID)
			}
			if len(g.Keys) != 1 || !g.Keys[0].IsActive {
				t.Fatalf("expected active key flag, got %+v", g.Keys)
			}
		}
	}

	rotated, err := client.RotateGroupLocalKey(ctx, created.Owner.ID)
	if err != nil {
		t.Fatalf("RotateGroupLocalKey: %v", err)
	}
	if rotated == "" || rotated == labKey {
		t.Fatalf("rotate did not change key")
	}
	revealed, err := client.GroupLocalKey(ctx, created.Owner.ID)
	if err != nil || revealed != rotated {
		t.Fatalf("reveal after rotate: %q %v", revealed, err)
	}

	limit := int64(12_000_000)
	if err := client.UpdateGroupLimits(ctx, created.Owner.ID, ipc.GroupLimitsUpdate{
		CommercialDailyLimitMicroUSD: &limit,
	}); err != nil {
		t.Fatalf("UpdateGroupLimits: %v", err)
	}
	groups, err = client.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups after limits: %v", err)
	}
	for _, g := range groups {
		if g.Owner.ID == created.Owner.ID && g.Commercial.DailyLimitMicroUSD != limit {
			t.Fatalf("commercial limit = %d", g.Commercial.DailyLimitMicroUSD)
		}
	}

	if err := client.DeleteGroup(ctx, store.DefaultOwnerID); err == nil {
		t.Fatalf("expected DeleteGroup(default) to fail")
	}
	if err := client.DeleteGroup(ctx, created.Owner.ID); err != nil {
		t.Fatalf("DeleteGroup: %v", err)
	}
	groups, err = client.ListGroups(ctx)
	if err != nil {
		t.Fatalf("ListGroups after delete: %v", err)
	}
	if len(groups) != 1 || groups[0].Owner.ID != store.DefaultOwnerID {
		t.Fatalf("expected only Default after delete, got %+v", groups)
	}
}
