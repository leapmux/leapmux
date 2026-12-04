package cmd

import (
	"context"
	"errors"
	"slices"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func reviewSetupUnit(ctx context.Context, d setupDestination, intent *pb.SetupIntent, status *pb.InspectSetupResponse, operation, requestedUnit, scope string) error {
	reply, err := d.result(ctx, status.DestinationId, operation, scope)
	if err != nil {
		return err
	}
	receipt := reply.GetReceipt()
	if !setupReceiptMatches(operation, status.DestinationId, scope, receipt) || receipt.GetJournalRevision() == "" {
		return developertools.ErrResultUnavailable
	}

	return selectReviewedUnit(intent, status, receipt, requestedUnit)
}

func selectReviewedUnit(intent *pb.SetupIntent, status *pb.InspectSetupResponse, receipt *pb.SetupReceipt, requestedUnit string) error {
	eligible := make(map[string]bool)
	for _, item := range receipt.Items {
		if item.CanSupersede && item.UnitId != "" {
			eligible[item.UnitId] = true
		}
	}
	unit := requestedUnit
	if unit == "" {
		if len(eligible) > 1 {
			return errors.New("more than one unit needs a fresh review. Use --unit with its ID from setup result")
		}
		for candidate := range eligible {
			unit = candidate
		}
	}
	if !eligible[unit] {
		return errors.New("the receipt has no matching unit that needs a fresh review")
	}
	items := make(map[string]*pb.SetupResultItem)
	markerOnly := false
	var startupUpdates *bool
	var skillsInUnit bool
	for _, item := range receipt.Items {
		if item.UnitId != unit {
			continue
		}
		if item.CanSupersede && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_MARKER {
			markerOnly = true
		}
		if item.CanSupersede && item.StartupUpdates != nil {
			startupUpdates = item.StartupUpdates
		}
		skillsInUnit = skillsInUnit || (item.CanSupersede && item.RecoveryMode == pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT)
		if item.ResourceId != "" {
			items[item.ResourceId] = item
		}
		if item.CanSupersede && item.SetSuggestions != pb.SetupSuggestion_SETUP_SUGGESTION_UNSPECIFIED {
			intent.SetSuggestions = item.SetSuggestions
		}
	}
	for _, repair := range intent.Repairs {
		if items[repair.ResourceId] == nil {
			return errors.New("the resource is outside the selected receipt unit")
		}
	}

	intent.Predecessors = []*pb.SetupPredecessor{{OperationId: receipt.OperationId, UnitId: unit, JournalRevision: receipt.JournalRevision}}
	if markerOnly {
		if len(intent.Repairs) != 0 || len(intent.Changes) != 0 || len(intent.Tools) != 0 || len(intent.CompareResourceIds) != 0 || intent.SetSuggestions != pb.SetupSuggestion_SETUP_SUGGESTION_UNSPECIFIED {
			return errors.New("the reviewed skill marker cannot be combined with another repair or tool choice")
		}
		intent.Mode = pb.SetupMode_SETUP_MODE_CONFIGURE
		return nil
	}
	if startupUpdates != nil {
		if len(intent.Repairs) != 0 || len(intent.Changes) != 0 || len(intent.Tools) != 0 {
			return errors.New("review the startup update policy without other selections")
		}
		intent.Mode = pb.SetupMode_SETUP_MODE_CONFIGURE
		intent.Changes = []*pb.SetupChoice{{
			Key:      &pb.SetupKey{Option: &pb.SetupKey_StartupUpdates{StartupUpdates: &pb.SetupUnit{}}},
			Selected: *startupUpdates,
		}}
		return nil
	}
	if receipt.RequestedMode == pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION {
		intent.Mode = receipt.RequestedMode
		return nil
	}
	if skillsInUnit {
		intent.Mode = pb.SetupMode_SETUP_MODE_RECOVER_SKILL_UNIT
		for _, resource := range status.Resources {
			item := items[resource.Id]
			if item == nil || item.Outcome == pb.SetupOutcome_SETUP_OUTCOME_APPLIED || slices.ContainsFunc(intent.Repairs, func(repair *pb.SetupRepair) bool {
				return repair.ResourceId == resource.Id
			}) {
				continue
			}
			switch resource.State {
			case pb.SetupState_SETUP_STATE_CURRENT, pb.SetupState_SETUP_STATE_ABSENT, pb.SetupState_SETUP_STATE_OUTDATED:
			default:
				return errors.New("the skill has a protected file. Supply its resource, revision, and decision")
			}
		}
	}
	if !skillsInUnit && len(intent.Repairs) == 0 && intent.SetSuggestions == pb.SetupSuggestion_SETUP_SUGGESTION_UNSPECIFIED {
		return errors.New("provide an exact repair for a remaining resource in the unit")
	}
	return nil
}
