package handler

import (
	"context"
	"fmt"
	"strings"

	"go.dfds.cloud/aad-aws-sync/internal/azure"
	"go.dfds.cloud/aad-aws-sync/internal/capsvc"
	"go.dfds.cloud/aad-aws-sync/internal/ssu_exchange"
	"go.dfds.cloud/aad-aws-sync/internal/util"
	"go.uber.org/zap"
)

// A missing/invalid snapshot must never be interpreted as every capability
// having been deleted. A legitimate deletion of the last capability needs
// manual cleanup instead.
func capabilityCleanupRoots(capabilities []*capsvc.GetCapabilitiesResponseContextCapability) (map[string]bool, error) {
	if len(capabilities) == 0 {
		return nil, fmt.Errorf("refusing capability cleanup: empty capability snapshot")
	}
	roots := make(map[string]bool, len(capabilities))
	for _, capability := range capabilities {
		if capability == nil || strings.TrimSpace(capability.RootID) == "" || strings.TrimSpace(capability.RootID) != capability.RootID {
			return nil, fmt.Errorf("refusing capability cleanup: missing or invalid capability root ID")
		}
		roots[strings.ToLower(capability.RootID)] = true
	}
	return roots, nil
}

// Only security groups inside the service's administrative unit are supplied
// here. Distribution groups must be removed through Exchange instead.
func cleanupCapabilityGroups(ctx context.Context, capabilities []*capsvc.GetCapabilitiesResponseContextCapability, groups *azure.GetAdministrativeUnitMembersResponse, remove func(context.Context, string) error) error {
	roots, err := capabilityCleanupRoots(capabilities)
	if err != nil {
		return err
	}
	prefix := strings.ToLower(azure.AZURE_CAPABILITY_GROUP_PREFIX + " ")
	for _, group := range groups.Value {
		name := strings.ToLower(group.DisplayName)
		if !strings.EqualFold(group.OdataType, "#microsoft.graph.group") || !strings.HasPrefix(name, prefix) {
			continue
		}
		root := strings.TrimPrefix(name, prefix)
		if strings.TrimSpace(root) == "" || roots[root] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		util.Logger.Info("Deleting group for removed capability", zap.String("groupId", group.ID), zap.String("displayName", group.DisplayName))
		if err := remove(ctx, group.ID); err != nil {
			return fmt.Errorf("deleting stale capability group %s: %w", group.DisplayName, err)
		}
	}
	return nil
}

func cleanupCapabilityAliases(ctx context.Context, capabilities []*capsvc.GetCapabilitiesResponseContextCapability, aliases []ssu_exchange.GetAliasesResponse, remove func(context.Context, string) error) error {
	roots, err := capabilityCleanupRoots(capabilities)
	if err != nil {
		return err
	}
	prefix := ssu_exchange.AZURE_CAPABILITY_GROUP_PREFIX + " "
	// Match AWS Root before Root, otherwise the capability would be parsed as
	// "<rootId> AWS". Unknown/legacy alias types are deliberately left alone.
	knownAliases := append(append([]Alias{}, SubAliases...), MainAlias)
	for _, alias := range aliases {
		if len(alias.Identity) < len(prefix) || !strings.EqualFold(alias.Identity[:len(prefix)], prefix) {
			continue
		}
		name := alias.Identity[len(prefix):]
		for _, kind := range knownAliases {
			suffix := " " + kind.DisplayName
			if !strings.HasSuffix(strings.ToLower(name), strings.ToLower(suffix)) {
				continue
			}
			root := name[:len(name)-len(suffix)]
			if strings.TrimSpace(root) == "" || roots[strings.ToLower(root)] {
				break
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			util.Logger.Info("Deleting Exchange group for removed capability", zap.String("displayName", alias.Identity))
			// RemoveAlias adds the managed Exchange prefix itself.
			if err := remove(ctx, name); err != nil {
				return fmt.Errorf("deleting stale capability alias %s: %w", alias.Identity, err)
			}
			break
		}
	}
	return nil
}
