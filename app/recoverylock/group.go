package recoverylock

import (
	"context"

	"fmt"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/cosmos/cosmos-sdk/types/query"
	"github.com/cosmos/cosmos-sdk/x/group"
)

type GroupReader interface {
	GroupMembers(ctx context.Context, req *group.QueryGroupMembersRequest) (*group.QueryGroupMembersResponse, error)
	GroupInfo(ctx context.Context, req *group.QueryGroupInfoRequest) (*group.QueryGroupInfoResponse, error)
	GroupPolicyInfo(ctx context.Context, req *group.QueryGroupPolicyInfoRequest) (*group.QueryGroupPolicyInfoResponse, error)
	Proposal(ctx context.Context, req *group.QueryProposalRequest) (*group.QueryProposalResponse, error)
}

func (l *Lock) SetGroup(reader GroupReader) { l.groups = reader }

func (l *Lock) checkGroup(ctx context.Context, msg sdk.Msg) error {
	if l.groups == nil {
		return nil
	}

	switch m := msg.(type) {
	case *group.MsgSubmitProposal:
		return l.checkGroupPolicy(ctx, m.GroupPolicyAddress)
	case *group.MsgExec:
		return l.checkGroupProposal(ctx, m.ProposalId)
	case *group.MsgVote:
		return l.checkGroupProposal(ctx, m.ProposalId)
	case *group.MsgWithdrawProposal:
		return l.checkGroupProposal(ctx, m.ProposalId)
	case *group.MsgUpdateGroupPolicyAdmin:
		return l.checkGroupPolicy(ctx, m.GroupPolicyAddress)
	case *group.MsgUpdateGroupPolicyDecisionPolicy:
		return l.checkGroupPolicy(ctx, m.GroupPolicyAddress)
	case *group.MsgUpdateGroupPolicyMetadata:
		return l.checkGroupPolicy(ctx, m.GroupPolicyAddress)
	default:
		return nil
	}
}

func (l *Lock) checkGroupProposal(ctx context.Context, id uint64) error {
	result, err := l.groups.Proposal(ctx, &group.QueryProposalRequest{ProposalId: id})
	if err == nil {
		for _, proposer := range result.Proposal.Proposers {
			if l.listedAccount(proposer) {
				return errLocked
			}
		}

		return l.checkGroupPolicy(ctx, result.Proposal.GroupPolicyAddress)
	}

	return nil
}

func (l *Lock) checkGroupPolicy(ctx context.Context, address string) error {
	if l.listedAccount(address) {
		return errLocked
	}

	policy, err := l.groups.GroupPolicyInfo(ctx, &group.QueryGroupPolicyInfoRequest{Address: address})
	if err == nil {
		if l.listedAccount(policy.Info.Admin) {
			return errLocked
		}

		info, err := l.groups.GroupInfo(ctx, &group.QueryGroupInfoRequest{GroupId: policy.Info.GroupId})
		if err == nil && l.listedAccount(info.Info.Admin) {
			return errLocked
		}

		return l.checkGroupMembers(ctx, policy.Info.GroupId)
	}

	return nil
}

func (l *Lock) checkGroupMembers(ctx context.Context, groupID uint64) error {
	page := &query.PageRequest{Limit: 100}
	for {
		result, err := l.groups.GroupMembers(ctx, &group.QueryGroupMembersRequest{
			GroupId: groupID, Pagination: page,
		})
		if err != nil {
			return fmt.Errorf("read group members: %w", err)
		}

		for _, member := range result.Members {
			if l.listedAccount(member.Member.Address) {
				return errLocked
			}
		}

		if result.Pagination == nil || len(result.Pagination.NextKey) == 0 {
			return nil
		}

		page.Key = result.Pagination.NextKey
	}
}
