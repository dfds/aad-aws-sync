package handler

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/joomcode/errorx"
	"go.dfds.cloud/aad-aws-sync/internal/azure"
	"go.dfds.cloud/aad-aws-sync/internal/capsvc"
	"go.dfds.cloud/aad-aws-sync/internal/config"
	"go.dfds.cloud/aad-aws-sync/internal/util"
	"go.uber.org/zap"
	"golang.org/x/sync/semaphore"
)

const CAPABILITY_GROUP_PREFIX = "CI_SSU_Cap -"
const CapabilityServiceToAzureAdName = "capSvc2Aad"

func Capsvc2AadHandler(ctx context.Context) error {
	conf, err := config.LoadConfig()
	if err != nil {
		return err
	}

	groupsInAzure := make(map[string]*azure.Group)
	capabilitiesByRootId := make(map[string]*capsvc.GetCapabilitiesResponseContextCapability)
	client := capsvc.NewCapSvcClient(capsvc.Config{
		Host:         conf.CapSvc.Host,
		TenantId:     conf.Azure.TenantId,
		ClientId:     conf.CapSvc.ClientId,
		ClientSecret: conf.CapSvc.ClientSecret,
		Scope:        conf.CapSvc.TokenScope,
	})

	capabilities, err := client.GetCapabilities()
	if err != nil {
		return err
	}
	if _, err := capabilityCleanupRoots(capabilities); err != nil {
		return err
	}
	capabilities = filterIgnoredMembers(capabilities)

	azureClient := azure.NewAzureClient(azure.Config{
		TenantId:             conf.Azure.TenantId,
		ClientId:             conf.Azure.ClientId,
		ClientSecret:         conf.Azure.ClientSecret,
		InternalDomainSuffix: conf.Azure.InternalDomainSuffix,
	})

	aUnits, err := azureClient.GetAdministrativeUnits()
	if err != nil {
		return err
	}

	aUnit := aUnits.GetUnit("Team - Cloud Engineering - Self service")
	if aUnit == nil {
		return errors.New("unable to find administrative unit")
	}

	aUnitMembers, err := azureClient.GetAdministrativeUnitMembers(aUnit.ID)
	if err != nil {
		return err
	}

	err = cleanupCapabilityGroups(ctx, capabilities, aUnitMembers, azureClient.DeleteGroup)
	if err != nil {
		return err
	}

	err = findDuplicateGroupsAndEliminate(azureClient, aUnit.ID, aUnitMembers, capabilities)
	if err != nil {
		return err
	}

	aUnitMembers, err = azureClient.GetAdministrativeUnitMembers(aUnit.ID)
	if err != nil {
		return err
	}

	for _, capability := range capabilities {
		capabilitiesByRootId[capability.RootID] = capability
	}

	{
		ctx := context.Background()
		var waitGroup sync.WaitGroup
		sem := semaphore.NewWeighted(50)
		var lock *sync.Mutex = &sync.Mutex{}
		for _, member := range aUnitMembers.Value {
			select {
			case <-ctx.Done():
				util.Logger.Info("Job cancelled", zap.String("jobName", CapabilityServiceToAzureAdName))
				return nil
			default:
				waitGroup.Add(1)
				member := member
				go func() error {
					sem.Acquire(ctx, 1)
					defer sem.Release(1)
					defer waitGroup.Done()

					group := &azure.Group{
						DisplayName: member.DisplayName,
						ID:          member.ID,
						Members:     []*azure.Member{},
					}
					groupMembers, err := azureClient.GetGroupMembers(member.ID)
					if err != nil {
						return err
					}

					for _, groupMember := range groupMembers.Value {
						group.Members = append(group.Members, &azure.Member{
							ID:                groupMember.ID,
							DisplayName:       groupMember.DisplayName,
							UserPrincipalName: groupMember.UserPrincipalName,
						})
					}

					lock.Lock()
					groupsInAzure[group.DisplayName] = group
					lock.Unlock()
					return nil
				}()
			}
		}

		waitGroup.Wait()
	}

	for rootId, capability := range capabilitiesByRootId {
		select {
		case <-ctx.Done():
			util.Logger.Info("Job cancelled", zap.String("jobName", CapabilityServiceToAzureAdName))
			return nil
		default:
		}
		azureGroupName := fmt.Sprintf("%s %s", CAPABILITY_GROUP_PREFIX, rootId)
		var azureGroup *azure.Group

		// Check if Capability has a group in Azure AD, if it doesn't create it
		if resp, ok := groupsInAzure[azureGroupName]; !ok {
			util.Logger.Info(fmt.Sprintf("Capability %s doesn't exist in Azure, creating.\n", rootId), zap.String("jobName", CapabilityServiceToAzureAdName))
			createGroupRequest := azure.CreateAdministrativeUnitGroupRequest{
				OdataType:       "#Microsoft.Graph.Group",
				Description:     "[Automated] - aad-aws-sync",
				DisplayName:     azure.GenerateAzureGroupDisplayName(rootId),
				MailNickname:    azure.GenerateAzureGroupMailPrefix(rootId),
				GroupTypes:      []interface{}{},
				MailEnabled:     false,
				SecurityEnabled: true,

				ParentAdministrativeUnitId: aUnit.ID,
			}
			resp, err := azureClient.CreateAdministrativeUnitGroup(ctx, createGroupRequest)
			if err != nil {
				return err
			}

			azureGroup = &azure.Group{ID: resp.ID, DisplayName: resp.DisplayName}
		} else {
			azureGroup = resp
		}

		// Add missing members in Azure AD group
		if azureGroup != nil {
			for _, capMember := range capability.Members {
				select {
				case <-ctx.Done():
					util.Logger.Info("Job cancelled", zap.String("jobName", CapabilityServiceToAzureAdName))
					return nil
				default:
				}

				// Only sync members who have third-party access.
				if !capMember.HasAccessToThirdParty {
					util.Logger.Debug(fmt.Sprintf("Skipping member %s in capability %s: HasAccessToThirdParty is false", capMember.Email, capability.RootID), zap.String("jobName", CapabilityServiceToAzureAdName))
					continue
				}

				// Prefer the UserID supplied by selfservice-api, which is the user's
				// UPN and is authoritative even when it differs from their email.
				upn := capMember.UserID
				if upn == "" {
					// Fallback for members without a UserID (e.g. selfservice-api not yet
					// upgraded): resolve the UPN the legacy way via the member's email.
					upn = capMember.Email
					// treat user as external, look up UPN manually
					if azureClient.IsUserExternal(upn) {
						resp, err := azureClient.GetUserViaEmail(capMember.Email)
						if err != nil {
							return fmt.Errorf("capability %s, resolving external member %s: %w", capability.RootID, capMember.Email, err)
						}
						upn = resp.UserPrincipalName
					}
				}

				if !azureGroup.HasMember(upn) {
					util.Logger.Debug(fmt.Sprintf("Azure group %s missing member %s, adding.\n", azureGroup.DisplayName, upn), zap.String("jobName", CapabilityServiceToAzureAdName))

					err = azureClient.AddGroupMember(azureGroup.ID, upn)
					if err != nil {
						if errorx.IsOfType(err, azure.AdUserNotFound) {
							util.Logger.Debug(err.Error(), zap.String("jobName", CapabilityServiceToAzureAdName))
							continue
						}
						if errorx.IsOfType(err, azure.HttpError403) {
							util.Logger.Debug(err.Error(), zap.String("jobName", CapabilityServiceToAzureAdName))
							continue
						}

						return fmt.Errorf("capability %s, adding member %s to group %s: %w", capability.RootID, upn, azureGroup.DisplayName, err)
					}
				}
			}

			//Delete members no longer in capability from Azure AD Group
			for _, member := range azureGroup.Members {
				select {
				case <-ctx.Done():
					util.Logger.Info("Job cancelled", zap.String("jobName", CapabilityServiceToAzureAdName))
					return nil
				default:
				}

				// Ignored service accounts are left untouched, never removed.
				if ShouldIgnoreUser(member.UserPrincipalName) {
					continue
				}

				upn := member.UserPrincipalName
				// treat user as external, look up UPN manually
				if azureClient.IsUserExternal(upn) {
					resp, err := azureClient.GetUserViaUPN(member.UserPrincipalName)
					if err != nil {
						return fmt.Errorf("capability %s, resolving stale member %s: %w", capability.RootID, member.UserPrincipalName, err)
					}
					upn = resp.Mail
				}

				if !capability.HasMember(upn) {
					util.Logger.Debug(fmt.Sprintf("Azure group %s contains stale member %s, removing.\n", azureGroup.DisplayName, upn), zap.String("jobName", CapabilityServiceToAzureAdName))
					err = azureClient.DeleteGroupMember(azureGroup.ID, member.ID)
					if err != nil {
						return fmt.Errorf("capability %s, removing member %s from group %s: %w", capability.RootID, upn, azureGroup.DisplayName, err)
					}
				}
			}

		}
	}
	return nil
}

func findDuplicateGroupsAndEliminate(client *azure.Client, aUnitId string, groups *azure.GetAdministrativeUnitMembersResponse, capabilities []*capsvc.GetCapabilitiesResponseContextCapability) error {
	for _, capability := range capabilities {
		groupName := azure.GenerateAzureGroupDisplayName(capability.RootID)
		var matches []azure.GetAdministrativeUnitMembersResponseUnit
		for _, group := range groups.Value {
			if group.DisplayName == groupName {
				matches = append(matches, group)
			}
		}
		if len(matches) > 1 {
			util.Logger.Info(fmt.Sprintf("Duplicate groups found for Capability %s, eliminating excess", capability.RootID), zap.String("jobName", CapabilityServiceToAzureAdName))
			oldest := matches[0]
			oldestIndex := 0
			for i, group := range matches {
				if group.CreatedDateTime.Before(oldest.CreatedDateTime) {
					oldest = group
					oldestIndex = i
				}
				util.Logger.Debug(fmt.Sprintf("%s (%s) - %s", group.CreatedDateTime, group.ID, group.DisplayName), zap.String("jobName", CapabilityServiceToAzureAdName))
			}
			groupsWithoutOldest := append(matches[:oldestIndex], matches[oldestIndex+1:]...)
			util.Logger.Debug(fmt.Sprintf("Oldest is %s - %s", oldest.ID, oldest.CreatedDateTime), zap.String("jobName", CapabilityServiceToAzureAdName))
			for _, group := range groupsWithoutOldest {
				util.Logger.Info(fmt.Sprintf("Removing group %s (%s)", group.ID, group.DisplayName), zap.String("jobName", CapabilityServiceToAzureAdName))
				err := client.DeleteAdministrativeUnitGroup(aUnitId, group.ID)
				if err != nil {
					return err
				}
			}
		}
	}
	return nil
}
