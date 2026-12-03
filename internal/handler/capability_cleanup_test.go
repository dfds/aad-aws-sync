package handler

import (
	"context"
	"errors"
	"testing"

	require "github.com/stretchr/testify/assert"
	"go.dfds.cloud/aad-aws-sync/internal/azure"
	"go.dfds.cloud/aad-aws-sync/internal/capsvc"
	"go.dfds.cloud/aad-aws-sync/internal/ssu_exchange"
	"go.dfds.cloud/aad-aws-sync/internal/util"
	"go.uber.org/zap"
)

func cleanupTestLogger(t *testing.T) {
	old := util.Logger
	util.Logger = zap.NewNop()
	t.Cleanup(func() { util.Logger = old })
}

func TestCleanupCapabilityGroups(t *testing.T) {
	cleanupTestLogger(t)
	groups := &azure.GetAdministrativeUnitMembersResponse{Value: []azure.GetAdministrativeUnitMembersResponseUnit{
		{ID: "active", DisplayName: "CI_SSU_Cap - live", OdataType: "#microsoft.graph.group"},
		{ID: "stale", DisplayName: "CI_SSU_Cap - deleted", OdataType: "#microsoft.graph.group"},
		{ID: "other", DisplayName: "Unmanaged", OdataType: "#microsoft.graph.group"},
		{ID: "user", DisplayName: "CI_SSU_Cap - deleted", OdataType: "#microsoft.graph.user"},
	}}
	var deleted []string
	err := cleanupCapabilityGroups(context.Background(), []*capsvc.GetCapabilitiesResponseContextCapability{{RootID: "LIVE"}}, groups, func(_ context.Context, id string) error { deleted = append(deleted, id); return nil })
	require.NoError(t, err)
	require.Equal(t, []string{"stale"}, deleted)
}

func TestCleanupCapabilityAliases(t *testing.T) {
	cleanupTestLogger(t)
	var aliases []ssu_exchange.GetAliasesResponse
	for _, suffix := range []string{"Root", "AWS Root", "AWS Billing", "AWS Security", "AWS Operations"} {
		aliases = append(aliases, ssu_exchange.GetAliasesResponse{Identity: "CI_SSU_Ex - deleted " + suffix}, ssu_exchange.GetAliasesResponse{Identity: "CI_SSU_Ex - live " + suffix})
	}
	aliases = append(aliases, ssu_exchange.GetAliasesResponse{Identity: "Unmanaged Root"}, ssu_exchange.GetAliasesResponse{Identity: "CI_SSU_Ex - deleted Custom"})
	var deleted []string
	err := cleanupCapabilityAliases(context.Background(), []*capsvc.GetCapabilitiesResponseContextCapability{{RootID: "live"}}, aliases, func(_ context.Context, name string) error { deleted = append(deleted, name); return nil })
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"deleted Root", "deleted AWS Root", "deleted AWS Billing", "deleted AWS Security", "deleted AWS Operations"}, deleted)
}

func TestCleanupRefusesInvalidCapabilitySnapshot(t *testing.T) {
	cleanupTestLogger(t)
	for _, caps := range [][]*capsvc.GetCapabilitiesResponseContextCapability{nil, {}, {nil}, {{RootID: ""}}, {{RootID: "live"}, {RootID: " "}}, {{RootID: " live "}}} {
		called := false
		remove := func(context.Context, string) error { called = true; return nil }
		require.Error(t, cleanupCapabilityGroups(context.Background(), caps, &azure.GetAdministrativeUnitMembersResponse{Value: []azure.GetAdministrativeUnitMembersResponseUnit{{ID: "stale", DisplayName: "CI_SSU_Cap - deleted", OdataType: "#microsoft.graph.group"}}}, remove))
		require.Error(t, cleanupCapabilityAliases(context.Background(), caps, []ssu_exchange.GetAliasesResponse{{Identity: "CI_SSU_Ex - deleted Root"}}, remove))
		require.False(t, called)
	}
}

func TestCleanupPropagatesFailuresAndCancellation(t *testing.T) {
	cleanupTestLogger(t)
	caps := []*capsvc.GetCapabilitiesResponseContextCapability{{RootID: "live"}}
	aliases := []ssu_exchange.GetAliasesResponse{{Identity: "CI_SSU_Ex - deleted Root"}, {Identity: "CI_SSU_Ex - deleted AWS Root"}}
	failure := errors.New("deletion denied")
	calls := 0
	err := cleanupCapabilityAliases(context.Background(), caps, aliases, func(context.Context, string) error { calls++; return failure })
	require.ErrorIs(t, err, failure)
	require.Equal(t, 1, calls)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, cleanupCapabilityAliases(ctx, caps, aliases, func(context.Context, string) error { t.Fatal("delete after cancellation"); return nil }), context.Canceled)
	groups := &azure.GetAdministrativeUnitMembersResponse{Value: []azure.GetAdministrativeUnitMembersResponseUnit{{ID: "stale", DisplayName: "CI_SSU_Cap - deleted", OdataType: "#microsoft.graph.group"}}}
	require.ErrorIs(t, cleanupCapabilityGroups(context.Background(), caps, groups, func(context.Context, string) error { return failure }), failure)
	require.ErrorIs(t, cleanupCapabilityGroups(ctx, caps, groups, func(context.Context, string) error { t.Fatal("delete after cancellation"); return nil }), context.Canceled)
}
