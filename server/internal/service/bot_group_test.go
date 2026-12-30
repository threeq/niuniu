package service_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/niuniu-dev/niuniu/internal/service"
	"github.com/niuniu-dev/niuniu/internal/store"
	testutil "github.com/niuniu-dev/niuniu/internal/testing"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type botGroupTestEnv struct {
	db       *sql.DB
	q        *store.Queries
	svc      *service.BotGroupService
	botSvc   *service.BotService
	ctx      context.Context
	owner1   service.OwnerRef
	owner2   service.OwnerRef
	orgOwner service.OwnerRef
}

func newBotGroupTestEnv(t *testing.T) *botGroupTestEnv {
	t.Helper()
	db, q := testutil.SetupDBRaw(t)
	authz := service.NewAuthz(q, db)
	return &botGroupTestEnv{
		db:       db,
		q:        q,
		svc:      service.NewBotGroupService(q, db, authz),
		botSvc:   service.NewBotService(q, db, authz),
		ctx:      context.Background(),
		owner1:   service.OwnerRef{Type: "user", ID: 1},
		owner2:   service.OwnerRef{Type: "user", ID: 2},
		orgOwner: service.OwnerRef{Type: "org", ID: 10},
	}
}

func (e *botGroupTestEnv) newBot(t *testing.T, owner service.OwnerRef, name, status string) store.Bot {
	t.Helper()
	if status == "" {
		status = service.BotStatusActive
	}
	b, err := e.q.CreateBot(e.ctx, store.CreateBotParams{
		OwnerType: owner.Type,
		OwnerID:   owner.ID,
		Name:      name,
		Status:    status,
		Settings:  "{}",
	})
	require.NoError(t, err)
	return b
}

func (e *botGroupTestEnv) newGroup(t *testing.T, owner service.OwnerRef, name string) store.BotGroup {
	t.Helper()
	g, err := e.svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{
		Owner: owner,
		Name:  name,
	})
	require.NoError(t, err)
	return g
}

func TestBotGroupService_CRUDAndValidation(t *testing.T) {
	e := newBotGroupTestEnv(t)
	uid := int64(1)
	g, err := e.svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{
		Owner:       e.owner1,
		Name:        " 运维协作组 ",
		Description: "desc",
		Settings:    `{"announce":true}`,
		CreatedBy:   &uid,
	})
	require.NoError(t, err)
	assert.Equal(t, "运维协作组", g.Name)
	assert.Equal(t, "active", g.Status)
	assert.Equal(t, `{"announce":true}`, g.Settings)
	assert.Equal(t, e.owner1.Type, g.OwnerType)
	assert.Equal(t, e.owner1.ID, g.OwnerID)

	// Duplicate name for same owner rejected; same name for another owner ok.
	_, err = e.svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{Owner: e.owner1, Name: "运维协作组"})
	assert.ErrorIs(t, err, service.ErrBotGroupNameConflict)
	other, err := e.svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{Owner: e.owner2, Name: "运维协作组"})
	require.NoError(t, err)
	assert.Equal(t, int64(2), other.OwnerID)

	// Validation errors.
	_, err = e.svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{Owner: e.owner1, Name: "  "})
	assert.ErrorIs(t, err, service.ErrBotGroupNameRequired)
	_, err = e.svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{Owner: e.owner1, Name: string(make([]rune, 101))})
	assert.ErrorIs(t, err, service.ErrBotGroupNameInvalid)
	_, err = e.svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{Owner: e.owner1, Name: "x", Status: "weird"})
	assert.ErrorIs(t, err, service.ErrBotGroupInvalidStatus)
	_, err = e.svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{Owner: e.owner1, Name: "x", Settings: `{"api_key":"sk-secret"}`})
	assert.ErrorIs(t, err, service.ErrBotGroupSensitiveSettings)
	_, err = e.svc.CreateBotGroup(e.ctx, service.CreateBotGroupInput{Owner: e.owner1, Name: "x", Settings: `not-json`})
	assert.ErrorIs(t, err, service.ErrBotGroupInvalidSettings)

	// Cross-owner reads/writes are rejected as not found.
	_, err = e.svc.GetBotGroup(e.ctx, e.owner2, g.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)
	name := "changed"
	_, err = e.svc.UpdateBotGroup(e.ctx, e.owner2, g.ID, service.UpdateBotGroupInput{Name: &name})
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)
	assert.ErrorIs(t, e.svc.DeleteBotGroup(e.ctx, e.owner2, g.ID, &uid), service.ErrBotGroupNotFound)

	// Update partial fields.
	desc := "new desc"
	status := service.BotGroupStatusArchived
	updated, err := e.svc.UpdateBotGroup(e.ctx, e.owner1, g.ID, service.UpdateBotGroupInput{
		Description: &desc, Status: &status, ActorUserID: &uid,
	})
	require.NoError(t, err)
	assert.Equal(t, "new desc", updated.Description)
	assert.Equal(t, service.BotGroupStatusArchived, updated.Status)

	// Listing honors status filter and owner scope.
	all, err := e.svc.ListBotGroups(e.ctx, e.owner1, service.BotGroupListFilter{})
	require.NoError(t, err)
	require.Len(t, all, 1)
	active, err := e.svc.ListBotGroups(e.ctx, e.owner1, service.BotGroupListFilter{Status: "active"})
	require.NoError(t, err)
	assert.Empty(t, active)
	owner2Groups, err := e.svc.ListBotGroups(e.ctx, e.owner2, service.BotGroupListFilter{})
	require.NoError(t, err)
	require.Len(t, owner2Groups, 1)
	assert.Equal(t, other.ID, owner2Groups[0].ID)

	// Delete removes the group and writes an audit row.
	require.NoError(t, e.svc.DeleteBotGroup(e.ctx, e.owner1, g.ID, &uid))
	_, err = e.svc.GetBotGroup(e.ctx, e.owner1, g.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)
	audits, err := e.svc.ListBotGroupAuditEvents(e.ctx, e.owner1, g.ID, 20)
	require.NoError(t, err)
	types := make([]string, 0, len(audits))
	for _, a := range audits {
		types = append(types, a.EventType)
	}
	assert.Contains(t, types, "bot_group.created")
	assert.Contains(t, types, "bot_group.updated")
	assert.Contains(t, types, "bot_group.deleted")
}

func TestBotGroupService_MembersAndOwnerIsolation(t *testing.T) {
	e := newBotGroupTestEnv(t)
	uid := int64(1)
	botA := e.newBot(t, e.owner1, "bot-a", "")
	botB := e.newBot(t, e.owner1, "bot-b", "")
	foreignBot := e.newBot(t, e.owner2, "foreign-bot", "")
	archivedBot := e.newBot(t, e.owner1, "archived-bot", service.BotStatusArchived)
	orgBot := e.newBot(t, e.orgOwner, "org-bot", "")

	group := e.newGroup(t, e.owner1, "g1")
	orgGroup := e.newGroup(t, e.orgOwner, "org-g1")

	// Same-owner bot can join.
	member, err := e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{
		BotID: botA.ID, ActorUserID: &uid,
	})
	require.NoError(t, err)
	assert.Equal(t, botA.ID, member.BotID)
	assert.Equal(t, "member", member.Role)
	_, err = e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{
		BotID: botB.ID, Role: "moderator",
	})
	require.NoError(t, err)

	// Duplicate member rejected.
	_, err = e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{BotID: botA.ID})
	assert.ErrorIs(t, err, service.ErrBotGroupMemberExists)

	// Cross-owner bot rejected and audited.
	_, err = e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{
		BotID: foreignBot.ID, ActorUserID: &uid,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupOwnerMismatch)
	audits, err := e.svc.ListBotGroupAuditEvents(e.ctx, e.owner1, group.ID, 50)
	require.NoError(t, err)
	foundDenied := false
	for _, a := range audits {
		if a.EventType == "bot_group.member_add_denied" && a.Outcome == "denied" && a.Reason == "owner_mismatch" {
			foundDenied = true
			assert.Equal(t, foreignBot.ID, a.BotID.Int64)
		}
	}
	assert.True(t, foundDenied, "cross-owner member add must be audited")

	// Nonexistent and archived bots rejected.
	_, err = e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{BotID: 99999})
	assert.ErrorIs(t, err, service.ErrBotGroupBotNotFound)
	_, err = e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{BotID: archivedBot.ID})
	assert.ErrorIs(t, err, service.ErrBotGroupBotArchived)

	// Org group only accepts same-org bots, not a user bot.
	_, err = e.svc.AddBotGroupMember(e.ctx, e.orgOwner, orgGroup.ID, service.AddBotGroupMemberInput{BotID: botA.ID})
	assert.ErrorIs(t, err, service.ErrBotGroupOwnerMismatch)
	_, err = e.svc.AddBotGroupMember(e.ctx, e.orgOwner, orgGroup.ID, service.AddBotGroupMemberInput{BotID: orgBot.ID})
	require.NoError(t, err)

	// Cross-owner group access denied.
	_, err = e.svc.ListBotGroupMembers(e.ctx, e.owner2, group.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)
	_, err = e.svc.AddBotGroupMember(e.ctx, e.owner2, group.ID, service.AddBotGroupMemberInput{BotID: foreignBot.ID})
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)

	// List members returns enriched bot info.
	members, err := e.svc.ListBotGroupMembers(e.ctx, e.owner1, group.ID)
	require.NoError(t, err)
	require.Len(t, members, 2)
	names := []string{members[0].BotName, members[1].BotName}
	assert.ElementsMatch(t, []string{"bot-a", "bot-b"}, names)
	count, err := e.svc.CountBotGroupMembers(e.ctx, e.owner1, group.ID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)

	// Remove member; removing again not found.
	require.NoError(t, e.svc.RemoveBotGroupMember(e.ctx, e.owner1, group.ID, botB.ID, &uid))
	err = e.svc.RemoveBotGroupMember(e.ctx, e.owner1, group.ID, botB.ID, &uid)
	assert.ErrorIs(t, err, service.ErrBotGroupMemberNotFound)

	audits, err = e.svc.ListBotGroupAuditEvents(e.ctx, e.owner1, group.ID, 50)
	require.NoError(t, err)
	types := map[string]bool{}
	for _, a := range audits {
		types[a.EventType] = true
		assert.NotContains(t, a.Details, "secret")
	}
	assert.True(t, types["bot_group.member_added"])
	assert.True(t, types["bot_group.member_removed"])
}

func TestBotGroupService_MemberLimit(t *testing.T) {
	e := newBotGroupTestEnv(t)
	group := e.newGroup(t, e.owner1, "limited")
	for i := 0; i < service.MaxBotGroupMembers; i++ {
		b := e.newBot(t, e.owner1, fmt.Sprintf("b-%d", i), "")
		_, err := e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{BotID: b.ID})
		require.NoError(t, err)
	}
	extra := e.newBot(t, e.owner1, "extra", "")
	_, err := e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{BotID: extra.ID})
	assert.ErrorIs(t, err, service.ErrBotGroupMemberLimit)
}

func TestBotGroupService_MessagesBroadcastTargetIdempotencyPagination(t *testing.T) {
	e := newBotGroupTestEnv(t)
	botA := e.newBot(t, e.owner1, "bot-a", "")
	botB := e.newBot(t, e.owner1, "bot-b", "")
	botC := e.newBot(t, e.owner1, "bot-c", "")
	foreignBot := e.newBot(t, e.owner2, "foreign", "")
	group := e.newGroup(t, e.owner1, "chat")
	for _, id := range []int64{botA.ID, botB.ID} {
		_, err := e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{BotID: id})
		require.NoError(t, err)
	}

	// Broadcast: to_bot_id nil, persists only (no delivery side effects exist).
	m1, duplicated, err := e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner:       e.owner1,
		GroupID:     group.ID,
		SenderType:  service.BotGroupSenderTypeBot,
		SenderBotID: &botA.ID,
		Content:     "hello group",
		Metadata:    `{"topic":"ops"}`,
	})
	require.NoError(t, err)
	assert.False(t, duplicated)
	assert.False(t, m1.ToBotID.Valid)
	assert.Equal(t, "hello group", m1.Content)
	assert.Equal(t, `{"topic":"ops"}`, m1.Metadata)

	// Explicit target must be a group member; self target rejected.
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		ToBotID: &botA.ID, Content: "self",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageSelfTarget)
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		ToBotID: &botC.ID, Content: "not a member",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupTargetNotMember)
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		ToBotID: &foreignBot.ID, Content: "cross owner",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupTargetNotMember)

	// Sender must be a member (and bot owner must match group).
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botC.ID, Content: "nope",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupSenderNotMember)
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &foreignBot.ID, Content: "nope",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupSenderNotMember)
	// Group owner isolation.
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner2, GroupID: group.ID, SenderType: "bot", SenderBotID: &foreignBot.ID, Content: "nope",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)

	// Content/metadata validation.
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID, Content: "   ",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageEmpty)
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		Content: string(make([]byte, 33*1024)),
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageTooLong)
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		Content: "x", Metadata: `{"api_key":"sk-secret"}`,
	})
	assert.ErrorIs(t, err, service.ErrBotGroupSensitiveMetadata)
	_, _, err = e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		Content: "x", Kind: "weird",
	})
	assert.ErrorIs(t, err, service.ErrBotGroupMessageInvalidKind)

	// Explicit target to a valid member works.
	m2, _, err := e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		ToBotID: &botB.ID, Content: "delegate this", Kind: "delegate",
	})
	require.NoError(t, err)
	require.True(t, m2.ToBotID.Valid)
	assert.Equal(t, botB.ID, m2.ToBotID.Int64)
	assert.Equal(t, "delegate", m2.Kind)

	// Idempotency key deduplicates.
	k := "idem-1"
	m3, duplicated, err := e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		Content: "idem msg", IdempotencyKey: k,
	})
	require.NoError(t, err)
	assert.False(t, duplicated)
	m3dup, duplicated, err := e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		Content: "idem msg again", IdempotencyKey: k,
	})
	require.NoError(t, err)
	assert.True(t, duplicated)
	assert.Equal(t, m3.ID, m3dup.ID)
	assert.Equal(t, "idem msg", m3dup.Content)

	// Pagination: newest first, cursor before_id.
	all, err := e.svc.ListBotGroupMessages(e.ctx, e.owner1, group.ID, service.BotGroupMessageListFilter{})
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, m3.ID, all[0].ID)
	assert.Equal(t, m2.ID, all[1].ID)
	assert.Equal(t, m1.ID, all[2].ID)
	assert.Equal(t, "bot-a", all[0].SenderBotName)
	assert.Equal(t, "bot-b", all[1].TargetBotName)

	page, err := e.svc.ListBotGroupMessages(e.ctx, e.owner1, group.ID, service.BotGroupMessageListFilter{Limit: 2})
	require.NoError(t, err)
	require.Len(t, page, 2)
	assert.Equal(t, m3.ID, page[0].ID)
	assert.Equal(t, m2.ID, page[1].ID)

	page2, err := e.svc.ListBotGroupMessages(e.ctx, e.owner1, group.ID, service.BotGroupMessageListFilter{Limit: 2, BeforeID: m2.ID})
	require.NoError(t, err)
	require.Len(t, page2, 1)
	assert.Equal(t, m1.ID, page2[0].ID)

	// Cross-owner message read denied.
	_, err = e.svc.ListBotGroupMessages(e.ctx, e.owner2, group.ID, service.BotGroupMessageListFilter{})
	assert.ErrorIs(t, err, service.ErrBotGroupNotFound)

	// Deleting the group cascades members and messages.
	require.NoError(t, e.svc.DeleteBotGroup(e.ctx, e.owner1, group.ID, nil))
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM bot_group_messages WHERE group_id = ?`, group.ID).Scan(&n))
	assert.Equal(t, 0, n)
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM bot_group_members WHERE group_id = ?`, group.ID).Scan(&n))
	assert.Equal(t, 0, n)
}

func TestBotGroupService_DeleteBotCleansMembershipAndMessages(t *testing.T) {
	e := newBotGroupTestEnv(t)
	botA := e.newBot(t, e.owner1, "bot-a", "")
	botB := e.newBot(t, e.owner1, "bot-b", "")
	group := e.newGroup(t, e.owner1, "cleanup")
	_, err := e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{BotID: botA.ID})
	require.NoError(t, err)
	_, err = e.svc.AddBotGroupMember(e.ctx, e.owner1, group.ID, service.AddBotGroupMemberInput{BotID: botB.ID})
	require.NoError(t, err)
	msg, _, err := e.svc.PostBotGroupMessage(e.ctx, service.BotGroupMessageInput{
		Owner: e.owner1, GroupID: group.ID, SenderType: "bot", SenderBotID: &botA.ID,
		ToBotID: &botB.ID, Content: "hi",
	})
	require.NoError(t, err)

	// Deleting botA (sender) removes its membership and detaches its message ref.
	require.NoError(t, e.botSvc.DeleteBot(e.ctx, e.owner1, botA.ID))
	var n int
	require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM bot_group_members WHERE bot_id = ?`, botA.ID).Scan(&n))
	assert.Equal(t, 0, n)
	var sender, target sql.NullInt64
	require.NoError(t, e.db.QueryRow(`SELECT sender_bot_id, to_bot_id FROM bot_group_messages WHERE id = ?`, msg.ID).Scan(&sender, &target))
	assert.False(t, sender.Valid)
	assert.True(t, target.Valid)
	assert.Equal(t, botB.ID, target.Int64)

	// Deleting botB (target) detaches the target reference too.
	require.NoError(t, e.botSvc.DeleteBot(e.ctx, e.owner1, botB.ID))
	require.NoError(t, e.db.QueryRow(`SELECT sender_bot_id, to_bot_id FROM bot_group_messages WHERE id = ?`, msg.ID).Scan(&sender, &target))
	assert.False(t, target.Valid)
	members, err := e.svc.ListBotGroupMembers(e.ctx, e.owner1, group.ID)
	require.NoError(t, err)
	assert.Empty(t, members)
}

func TestBotGroupService_ListAccessibleAndOrgOwner(t *testing.T) {
	e := newBotGroupTestEnv(t)
	// Seed user 1 in org 10, user 2 not a member of org 10.
	for _, stmt := range []string{
		`INSERT INTO users (id, username, password_hash, role) VALUES (1,'u1','x','member')`,
		`INSERT INTO users (id, username, password_hash, role) VALUES (2,'u2','x','member')`,
		`INSERT INTO organizations (id, slug, name, created_by) VALUES (10,'org-a','Org A',1)`,
		`INSERT INTO org_members (org_id, user_id, role) VALUES (10,1,'member')`,
	} {
		_, err := e.db.Exec(stmt)
		require.NoError(t, err)
	}
	personal := e.newGroup(t, service.OwnerRef{Type: "user", ID: 1}, "personal")
	orgGroup := e.newGroup(t, e.orgOwner, "org")
	other := e.newGroup(t, service.OwnerRef{Type: "user", ID: 2}, "other")

	accessible, err := e.svc.ListAccessibleBotGroups(e.ctx, 1, service.BotGroupListFilter{})
	require.NoError(t, err)
	ids := []int64{}
	for _, g := range accessible {
		ids = append(ids, g.ID)
	}
	assert.ElementsMatch(t, []int64{personal.ID, orgGroup.ID}, ids)
	assert.NotContains(t, ids, other.ID)

	// Org member can add an org-owned bot.
	orgBot := e.newBot(t, e.orgOwner, "org-bot", "")
	_, err = e.svc.AddBotGroupMember(e.ctx, e.orgOwner, orgGroup.ID, service.AddBotGroupMemberInput{BotID: orgBot.ID})
	require.NoError(t, err)

	// Auth-off / uid 0 lists only the user:0 personal scope.
	zero, err := e.svc.ListAccessibleBotGroups(e.ctx, 0, service.BotGroupListFilter{})
	require.NoError(t, err)
	assert.Empty(t, zero)

	// A foreign user cannot read the org group.
	_, err = e.svc.GetBotGroup(e.ctx, service.OwnerRef{Type: "user", ID: 2}, orgGroup.ID)
	assert.True(t, errors.Is(err, service.ErrBotGroupNotFound))
}

func TestBotGroupService_ListBotGroupsForBot(t *testing.T) {
	e := newBotGroupTestEnv(t)
	botA := e.newBot(t, e.owner1, "bot-a", "")
	botB := e.newBot(t, e.owner1, "bot-b", "")
	botC := e.newBot(t, e.owner1, "bot-c", "")
	foreignBot := e.newBot(t, e.owner2, "bot-foreign", "")

	g1 := e.newGroup(t, e.owner1, "g1")
	g2 := e.newGroup(t, e.owner1, "g2")
	foreignGroup := e.newGroup(t, e.owner2, "foreign-g")

	_, err := e.svc.AddBotGroupMember(e.ctx, e.owner1, g1.ID, service.AddBotGroupMemberInput{BotID: botA.ID})
	require.NoError(t, err)
	_, err = e.svc.AddBotGroupMember(e.ctx, e.owner1, g1.ID, service.AddBotGroupMemberInput{BotID: botB.ID})
	require.NoError(t, err)
	_, err = e.svc.AddBotGroupMember(e.ctx, e.owner1, g2.ID, service.AddBotGroupMemberInput{BotID: botA.ID})
	require.NoError(t, err)

	// Bot A belongs to both groups, newest first, with member counts.
	groups, err := e.svc.ListBotGroupsForBot(e.ctx, e.owner1, botA.ID)
	require.NoError(t, err)
	require.Len(t, groups, 2)
	assert.Equal(t, g2.ID, groups[0].Group.ID)
	assert.Equal(t, int64(1), groups[0].MemberCount)
	assert.Equal(t, g1.ID, groups[1].Group.ID)
	assert.Equal(t, int64(2), groups[1].MemberCount)
	assert.Equal(t, "g1", groups[1].Group.Name)

	// Bot with no groups returns an empty slice.
	none, err := e.svc.ListBotGroupsForBot(e.ctx, e.owner1, botC.ID)
	require.NoError(t, err)
	assert.NotNil(t, none)
	assert.Empty(t, none)

	// Cross-owner bot is concealed as not found.
	_, err = e.svc.ListBotGroupsForBot(e.ctx, e.owner2, botA.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupBotNotFound)
	_, err = e.svc.ListBotGroupsForBot(e.ctx, e.owner1, foreignBot.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupBotNotFound)
	_, err = e.svc.ListBotGroupsForBot(e.ctx, e.owner1, 999999)
	assert.ErrorIs(t, err, service.ErrBotGroupBotNotFound)
	_, err = e.svc.ListBotGroupsForBot(e.ctx, e.owner1, 0)
	assert.ErrorIs(t, err, service.ErrBotGroupBotNotFound)

	// Cross-owner groups never leak even if a membership row points at them.
	_, err = e.db.Exec(`INSERT INTO bot_group_members (group_id, bot_id, role, enabled) VALUES (?, ?, 'member', 1)`, foreignGroup.ID, botA.ID)
	require.NoError(t, err)
	groups, err = e.svc.ListBotGroupsForBot(e.ctx, e.owner1, botA.ID)
	require.NoError(t, err)
	require.Len(t, groups, 2)
	_, err = e.db.Exec(`DELETE FROM bot_group_members WHERE group_id = ? AND bot_id = ?`, foreignGroup.ID, botA.ID)
	require.NoError(t, err)

	// Removing a member removes the group from the Bot's list.
	require.NoError(t, e.svc.RemoveBotGroupMember(e.ctx, e.owner1, g1.ID, botA.ID, nil))
	groups, err = e.svc.ListBotGroupsForBot(e.ctx, e.owner1, botA.ID)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	assert.Equal(t, g2.ID, groups[0].Group.ID)

	// Disabled membership rows are excluded.
	_, err = e.db.Exec(`UPDATE bot_group_members SET enabled = 0 WHERE group_id = ? AND bot_id = ?`, g2.ID, botA.ID)
	require.NoError(t, err)
	groups, err = e.svc.ListBotGroupsForBot(e.ctx, e.owner1, botA.ID)
	require.NoError(t, err)
	assert.Empty(t, groups)
	_, err = e.db.Exec(`UPDATE bot_group_members SET enabled = 1 WHERE group_id = ? AND bot_id = ?`, g2.ID, botA.ID)
	require.NoError(t, err)

	// Deleting the group removes it from the Bot's list.
	require.NoError(t, e.svc.DeleteBotGroup(e.ctx, e.owner1, g2.ID, nil))
	groups, err = e.svc.ListBotGroupsForBot(e.ctx, e.owner1, botA.ID)
	require.NoError(t, err)
	assert.Empty(t, groups)

	// Org-owned bots and groups work under the org owner.
	orgBot := e.newBot(t, e.orgOwner, "org-bot", "")
	orgGroup := e.newGroup(t, e.orgOwner, "org-group")
	_, err = e.svc.AddBotGroupMember(e.ctx, e.orgOwner, orgGroup.ID, service.AddBotGroupMemberInput{BotID: orgBot.ID})
	require.NoError(t, err)
	orgGroups, err := e.svc.ListBotGroupsForBot(e.ctx, e.orgOwner, orgBot.ID)
	require.NoError(t, err)
	require.Len(t, orgGroups, 1)
	assert.Equal(t, orgGroup.ID, orgGroups[0].Group.ID)
	assert.Equal(t, int64(1), orgGroups[0].MemberCount)
	// Personal-owner lookup cannot see the org Bot.
	_, err = e.svc.ListBotGroupsForBot(e.ctx, e.owner1, orgBot.ID)
	assert.ErrorIs(t, err, service.ErrBotGroupBotNotFound)
}
