package cmd

import (
	"context"
	"errors"
	"slices"

	"github.com/leapmux/leapmux/developertools"
	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func reviewSetupUnit(ctx context.Context, d setupDestination, intent *pb.SetupIntent, status *pb.InspectSetupResponse, operation, requestedUnit string) error {
	reply, err := d.result(ctx, status.DestinationId, operation)
	if err != nil {
		return err
	}
	receipt := reply.GetReceipt()
	if receipt.GetDestinationId() != status.DestinationId || receipt.GetOperationId() != operation || receipt.GetJournalRevision() == "" {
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
	for _, item := range receipt.Items {
		if item.UnitId != unit {
			continue
		}
		if item.CanSupersede && item.NextAction == pb.SetupRecovery_SETUP_RECOVERY_REVIEW_MARKER {
			markerOnly = true
		}
		if item.ResourceId != "" {
			items[item.ResourceId] = item
		}
		if item.CanSupersede && item.SetSuggestions != pb.SetupSuggestion_SETUP_SUGGESTION_UNSPECIFIED {
			intent.SetSuggestions = item.SetSuggestions
		}
	}
	if len(intent.Repairs) > 0 && items[intent.Repairs[0].ResourceId] == nil {
		return errors.New("the resource is outside the selected receipt unit")
	}

	intent.Predecessors = []*pb.SetupPredecessor{{OperationId: receipt.OperationId, UnitId: unit, JournalRevision: receipt.JournalRevision}}
	if markerOnly {
		if len(intent.Repairs) != 0 || len(intent.Changes) != 0 || len(intent.Tools) != 0 || len(intent.CompareResourceIds) != 0 || intent.SetSuggestions != pb.SetupSuggestion_SETUP_SUGGESTION_UNSPECIFIED {
			return errors.New("the reviewed skill marker cannot be combined with another repair or tool choice")
		}
		intent.Mode = pb.SetupMode_SETUP_MODE_CONFIGURE
		return nil
	}
	if mode := receipt.RequestedMode; mode == pb.SetupMode_SETUP_MODE_UNINSTALL_COMPLETION || mode == pb.SetupMode_SETUP_MODE_UNINSTALL_SKILLS {
		intent.Mode = mode
		return nil
	}

	var skillsInUnit bool
	for _, item := range items {
		if item.Key.GetSkillName() != "" || item.Key.GetSkillTarget() != "" {
			skillsInUnit = true
			break
		}
	}
	if skillsInUnit {
		for _, resource := range status.Resources {
			item := items[resource.Id]
			if item == nil || slices.ContainsFunc(intent.Repairs, func(repair *pb.SetupRepair) bool { return repair.ResourceId == resource.Id }) {
				continue
			}
			switch resource.State {
			case pb.SetupState_SETUP_STATE_CURRENT:
				continue
			case pb.SetupState_SETUP_STATE_ABSENT, pb.SetupState_SETUP_STATE_OUTDATED:
				intent.Repairs = append(intent.Repairs, &pb.SetupRepair{ResourceId: resource.Id, Revision: resource.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_BACK_UP_AND_REPLACE})
			default:
				if item.Outcome != pb.SetupOutcome_SETUP_OUTCOME_APPLIED {
					return errors.New("the skill has a protected file. Select it with --resource and --revision, then choose --keep or --force")
				}
			}
		}
	}
	if !skillsInUnit && len(intent.Repairs) == 0 && intent.SetSuggestions == pb.SetupSuggestion_SETUP_SUGGESTION_UNSPECIFIED {
		return errors.New("provide an exact repair for a remaining resource in the unit")
	}
	return nil
}
