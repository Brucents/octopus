package op

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupGroupDB(t *testing.T) {
	t.Helper()
	if err := db.InitDB("sqlite", filepath.Join(t.TempDir(), "groups.db"), false); err != nil {
		t.Fatal(err)
	}
	if err := InitCache(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
}

func createGroupTestChannel(t *testing.T, name string, keyNames ...string) *model.ChannelDetail {
	t.Helper()
	detail := &model.ChannelDetail{ChannelConfig: model.ChannelConfig{Name: name, Enabled: true, BaseURL: "https://upstream.invalid"}, Models: []string{"gpt-5"}}
	for _, keyName := range keyNames {
		detail.Keys = append(detail.Keys, model.ChannelKeyConfig{Name: keyName, Key: "test-value-" + keyName, Enabled: true})
		detail.Grants = append(detail.Grants, model.ChannelGrantConfig{ModelName: "gpt-5", KeyName: keyName, Protocols: model.ProtocolOpenAIChatCompletion})
	}
	created, err := ChannelCreate(detail, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func groupInputsForChannels(channelIDs ...int) []model.GroupItemInput {
	var inputs []model.GroupItemInput
	for _, id := range channelIDs {
		for _, grant := range ChannelGrantCandidates() {
			if grant.ChannelID == id {
				inputs = append(inputs, model.GroupItemInput{ChannelGrantID: grant.ID})
			}
		}
	}
	return inputs
}

func TestGroupKeyStrategyPersistenceLegacySnapshotAndCopies(t *testing.T) {
	setupGroupDB(t)
	channel := createGroupTestChannel(t, "channel", "key-b", "key-a")
	group, err := GroupCreate(&model.GroupCreateRequest{Name: "test", Items: groupInputsForChannels(channel.ID)}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if group.KeyStrategy != model.GroupKeyStrategyPriority || group.RelayConfig.KeyCooldownSeconds != 60 {
		t.Fatalf("new group defaults: %+v", group)
	}
	for _, item := range group.Items {
		if item.ChannelModelID <= 0 || item.ChannelKeyID <= 0 || !item.Available {
			t.Fatalf("snapshot missing node/key identity: %+v", item)
		}
	}
	roundRobin := model.GroupKeyStrategyRoundRobin
	if group, err = GroupUpdate(group.ID, &model.GroupUpdateRequest{KeyStrategy: &roundRobin}, context.Background()); err != nil {
		t.Fatal(err)
	}
	var persisted model.Group
	if err := db.GetDB().First(&persisted, group.ID).Error; err != nil {
		t.Fatal(err)
	}
	if persisted.KeyStrategy != roundRobin || group.KeyStrategy != roundRobin {
		t.Fatalf("strategy not persisted: %+v", persisted)
	}
	legacy := `{"member_max_attempts":2,"member_retry_interval_seconds":3,"member_non_stream_response_timeout_seconds":120,"member_stream_first_event_timeout_seconds":30,"member_cooldown_seconds":60,"member_affinity_seconds":0}`
	if err := db.GetDB().Model(&model.Group{}).Where("id = ?", group.ID).Updates(map[string]any{"key_strategy": "", "relay_config": legacy}).Error; err != nil {
		t.Fatal(err)
	}
	if err := groupRefreshCache(context.Background()); err != nil {
		t.Fatal(err)
	}
	snapshot, err := GroupGet(group.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.KeyStrategy != model.GroupKeyStrategyPriority || snapshot.RelayConfig.KeyCooldownSeconds != 60 || snapshot.RelayConfig.MemberAffinitySeconds != 0 {
		t.Fatalf("legacy snapshot normalization: %+v", snapshot)
	}
	snapshot.Items[0].Available = false
	snapshot.Items[0].ChannelKeyID = -1
	untouched, err := GroupGet(group.ID)
	if err != nil || !untouched.Items[0].Available || untouched.Items[0].ChannelKeyID <= 0 {
		t.Fatal("snapshot mutation changed group cache")
	}
	keys := ChannelKeysByChannel(channel.ID)
	if len(keys) != 2 || keys[0].Name != "key-a" || keys[1].Name != "key-b" {
		t.Fatalf("channel keys not sorted: %+v", keys)
	}
	keys[0].Key = "modified"
	if original, ok := ChannelKeyGet(keys[0].ID); !ok || original.Key == "modified" {
		t.Fatal("credential helper returned mutable cache data")
	}
	if _, exists := ChannelKeyGet(-1); exists {
		t.Fatal("unknown credential found")
	}
	channel.Keys[0].Enabled = false
	if _, err := ChannelUpdate(channel, context.Background()); err != nil {
		t.Fatal(err)
	}
	forward, err := GroupGetByName("test")
	if err != nil || len(forward.Items) != 2 || forward.Items[0].Available {
		t.Fatalf("unavailable active node position was discarded: %+v, %v", forward, err)
	}
}

func TestAutomaticKeysAppendInsideExistingNode(t *testing.T) {
	setupGroupDB(t)
	first := createGroupTestChannel(t, "first", "key-1")
	second := createGroupTestChannel(t, "second", "backup")
	group, err := GroupCreate(&model.GroupCreateRequest{
		Name: "auto", Mode: model.GroupModeFailover, Items: groupInputsForChannels(first.ID, second.ID),
		MatchRules: []model.GroupMatchRule{{Scope: "all", MatchRegex: "^gpt-5$"}},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	first.Keys = append(first.Keys, model.ChannelKeyConfig{Name: "key-2", Key: "test-value-key-2", Enabled: true})
	first.Grants = append(first.Grants, model.ChannelGrantConfig{ModelName: "gpt-5", KeyName: "key-2", Protocols: model.ProtocolOpenAIChatCompletion})
	if _, err := ChannelUpdate(first, context.Background()); err != nil {
		t.Fatal(err)
	}
	loaded, err := GroupGet(group.ID)
	if err != nil {
		t.Fatal(err)
	}
	group = &loaded
	if len(group.Items) != 3 || group.Items[0].ChannelID != first.ID || group.Items[1].ChannelID != first.ID || group.Items[2].ChannelID != second.ID || !group.Items[1].Automatic {
		t.Fatalf("new key broke node order: %+v", group.Items)
	}
	for i, item := range group.Items {
		if item.Priority != i+1 {
			t.Fatalf("unstable priorities: %+v", group.Items)
		}
	}
	for _, candidate := range ChannelGrantCandidates() {
		if candidate.ChannelModelID == 0 || candidate.ChannelKeyID == 0 {
			t.Fatalf("candidate identity missing: %+v", candidate)
		}
	}
}

func TestGroupRemoveItemsAtomicExclusions(t *testing.T) {
	setupGroupDB(t)
	first := createGroupTestChannel(t, "first", "manual", "auto-1", "auto-2")
	second := createGroupTestChannel(t, "backup", "backup")
	inputs := groupInputsForChannels(first.ID, second.ID)
	group, err := GroupCreate(&model.GroupCreateRequest{
		Name: "remove-node", MatchRules: []model.GroupMatchRule{{Scope: "all", MatchRegex: "^gpt-5$"}},
		Items: []model.GroupItemInput{inputs[2], inputs[3]}, // 保留一个手动 Key，其余 Key 自动匹配。
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var removedIDs, removedGrants []int
	active := 0
	for _, item := range group.Items {
		if item.ChannelID == first.ID {
			removedIDs = append(removedIDs, item.ID)
			removedGrants = append(removedGrants, item.ChannelGrantID)
			if item.Automatic {
				active = item.ID
			}
		}
	}
	if len(removedIDs) != 3 || active == 0 {
		t.Fatalf("expected a mixed manual/automatic multi-key node: %+v", group.Items)
	}
	if _, err := GroupUpdate(group.ID, &model.GroupUpdateRequest{ActiveItemID: &active}, context.Background()); err != nil {
		t.Fatal(err)
	}
	// 删除请求仍用旧快照的成员 ID；同期新增的其他节点 Key 必须保留。
	second.Keys = append(second.Keys, model.ChannelKeyConfig{Name: "new-backup", Key: "test-new-backup", Enabled: true})
	second.Grants = append(second.Grants, model.ChannelGrantConfig{ModelName: "gpt-5", KeyName: "new-backup", Protocols: model.ProtocolOpenAIChatCompletion})
	if _, err := ChannelUpdate(second, context.Background()); err != nil {
		t.Fatal(err)
	}
	request := &model.GroupUpdateRequest{RemoveItemIDs: append(slices.Clone(removedIDs), removedIDs[0], 999999)}
	group, err = GroupUpdate(group.ID, request, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(group.Items) != 2 || group.ActiveItemID != 0 {
		t.Fatalf("node removal lost concurrent members or active selection: %+v", group)
	}
	for i, item := range group.Items {
		if item.ChannelID != second.ID || item.Priority != i+1 {
			t.Fatalf("wrong surviving node/order: %+v", group.Items)
		}
	}
	wantExcluded := slices.Clone(removedGrants)
	slices.Sort(wantExcluded)
	gotExcluded := slices.Clone(group.ExcludedGrantIDs)
	slices.Sort(gotExcluded)
	if !slices.Equal(gotExcluded, wantExcluded) {
		t.Fatalf("removed matching grants were not excluded: %v, want %v", gotExcluded, wantExcluded)
	}
	var persisted model.Group
	if err := db.GetDB().Preload("Items").First(&persisted, group.ID).Error; err != nil {
		t.Fatal(err)
	}
	slices.Sort(persisted.ExcludedGrantIDs)
	if len(persisted.Items) != 2 || persisted.ActiveItemID != 0 || !slices.Equal(persisted.ExcludedGrantIDs, wantExcluded) {
		t.Fatalf("removal/exclusions were not persisted together: %+v", persisted)
	}
	// 渠道再次同步不得把已删除节点自动加回。
	if _, err := ChannelUpdate(first, context.Background()); err != nil {
		t.Fatal(err)
	}
	if group, err = GroupUpdate(group.ID, request, context.Background()); err != nil || len(group.Items) != 2 {
		t.Fatalf("removal was not idempotent or auto-matching readded node: %+v, %v", group, err)
	}
	// 后续主动解除一个排除后会创建新成员，重放旧删除请求不能删掉新成员。
	excluded := slices.Clone(group.ExcludedGrantIDs[1:])
	group, err = GroupUpdate(group.ID, &model.GroupUpdateRequest{ExcludedGrantIDs: &excluded}, context.Background())
	if err != nil || len(group.Items) != 3 {
		t.Fatalf("failed to readd grant: %+v, %v", group, err)
	}
	for _, item := range group.Items {
		if item.ChannelID == first.ID && slices.Contains(removedIDs, item.ID) {
			t.Fatalf("readded membership reused removed ID: %+v", item)
		}
	}
	if group, err = GroupUpdate(group.ID, request, context.Background()); err != nil || len(group.Items) != 3 {
		t.Fatalf("old removal request deleted a readded member: %+v, %v", group, err)
	}
}

func TestGroupRemoveItemsCompatibilityAndValidation(t *testing.T) {
	setupGroupDB(t)
	channel := createGroupTestChannel(t, "channel", "key-1", "key-2")
	group, err := GroupCreate(&model.GroupCreateRequest{
		Name: "remove-compatibility", MatchRules: []model.GroupMatchRule{{Scope: "all", MatchRegex: "^gpt-5$"}},
	}, context.Background())
	if err != nil {
		t.Fatal(err)
	}
	itemID := group.Items[0].ID
	items := groupInputsForChannels(channel.ID)
	excluded := []int{}
	for _, test := range []struct {
		name string
		req  model.GroupUpdateRequest
	}{
		{"batch_with_items", model.GroupUpdateRequest{RemoveItemIDs: []int{itemID}, Items: &items}},
		{"batch_with_exclusions", model.GroupUpdateRequest{RemoveItemIDs: []int{itemID}, ExcludedGrantIDs: &excluded}},
		{"batch_with_single", model.GroupUpdateRequest{RemoveItemIDs: []int{itemID}, RemoveItemID: &itemID}},
		{"empty_batch_with_single", model.GroupUpdateRequest{RemoveItemIDs: []int{}, RemoveItemID: &itemID}},
		{"single_with_items", model.GroupUpdateRequest{RemoveItemID: &itemID, Items: &items}},
		{"single_with_exclusions", model.GroupUpdateRequest{RemoveItemID: &itemID, ExcludedGrantIDs: &excluded}},
		{"nonpositive_batch_id", model.GroupUpdateRequest{RemoveItemIDs: []int{itemID, 0}}},
		{"negative_batch_id", model.GroupUpdateRequest{RemoveItemIDs: []int{-1}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := GroupUpdate(group.ID, &test.req, context.Background()); err == nil || !strings.Contains(err.Error(), "remove_item") {
				t.Fatalf("expected removal validation error, got %v", err)
			}
			loaded, err := GroupGet(group.ID)
			if err != nil || len(loaded.Items) != 2 || len(loaded.ExcludedGrantIDs) != 0 {
				t.Fatalf("validation failure mutated group: %+v, %v", loaded, err)
			}
		})
	}
	// 删除与其他字段共用事务，后续校验失败时删除及排除必须回滚。
	if _, err := GroupUpdate(group.ID, &model.GroupUpdateRequest{RemoveItemIDs: []int{itemID}, ActiveItemID: &itemID}, context.Background()); err == nil {
		t.Fatal("selecting a removed member should fail")
	}
	if err := groupRefreshCache(context.Background()); err != nil {
		t.Fatal(err)
	}
	if loaded, err := GroupGet(group.ID); err != nil || len(loaded.Items) != 2 || len(loaded.ExcludedGrantIDs) != 0 {
		t.Fatalf("failed update was not rolled back in database: %+v, %v", loaded, err)
	}
	removedGrant := group.Items[0].ChannelGrantID
	group, err = GroupUpdate(group.ID, &model.GroupUpdateRequest{RemoveItemID: &itemID}, context.Background())
	if err != nil || len(group.Items) != 1 || len(group.ExcludedGrantIDs) != 1 || group.ExcludedGrantIDs[0] != removedGrant {
		t.Fatalf("legacy single-member removal changed: %+v, %v", group, err)
	}
}

func TestManualSelectionSurvivesMemberAndChannelKeyRemoval(t *testing.T) {
	for _, mutation := range []string{"group_items", "channel_key", "channel_grant", "channel_model", "channel"} {
		t.Run(mutation, func(t *testing.T) {
			setupGroupDB(t)
			channel := createGroupTestChannel(t, "channel", "key-1", "key-2")
			group, err := GroupCreate(&model.GroupCreateRequest{Name: "manual", Items: groupInputsForChannels(channel.ID)}, context.Background())
			if err != nil {
				t.Fatal(err)
			}
			active := group.Items[0].ID
			if group, err = GroupUpdate(group.ID, &model.GroupUpdateRequest{ActiveItemID: &active}, context.Background()); err != nil {
				t.Fatal(err)
			}
			want := group.Items[1].ID
			switch mutation {
			case "group_items":
				items := []model.GroupItemInput{{ChannelGrantID: group.Items[1].ChannelGrantID}}
				_, err = GroupUpdate(group.ID, &model.GroupUpdateRequest{Items: &items}, context.Background())
			case "channel_key":
				channel.Keys = channel.Keys[1:]
				channel.Grants = channel.Grants[1:]
				_, err = ChannelUpdate(channel, context.Background())
			case "channel_grant":
				channel.Grants = channel.Grants[1:]
				_, err = ChannelUpdate(channel, context.Background())
			case "channel_model":
				channel.Models, channel.Grants = nil, nil
				_, err = ChannelUpdate(channel, context.Background())
				want = 0
			case "channel":
				err = ChannelDel(channel.ID, context.Background())
				want = 0
			}
			if err != nil {
				t.Fatal(err)
			}
			loaded, err := GroupGet(group.ID)
			group = &loaded
			if err != nil || group.ActiveItemID != want {
				t.Fatalf("active item=%d, want=%d, error=%v", group.ActiveItemID, want, err)
			}
			var persisted model.Group
			if err := db.GetDB().First(&persisted, group.ID).Error; err != nil || persisted.ActiveItemID != want {
				t.Fatalf("active selection not persisted: %+v, %v", persisted, err)
			}
		})
	}
}

func TestGroupAutoMigrateAddsNonNullStrategyWithDefault(t *testing.T) {
	conn, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "legacy.db")), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := conn.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := conn.Exec("CREATE TABLE groups (id integer PRIMARY KEY, name text, mode text, active_item_id integer, relay_config text)").Error; err != nil {
		t.Fatal(err)
	}
	if err := conn.Exec("INSERT INTO groups (id, name, mode, active_item_id, relay_config) VALUES (1, 'legacy', 'manual', 0, '{}')").Error; err != nil {
		t.Fatal(err)
	}
	if err := conn.AutoMigrate(&model.Group{}); err != nil {
		t.Fatal(err)
	}
	var group model.Group
	if err := conn.First(&group, 1).Error; err != nil || group.KeyStrategy != model.GroupKeyStrategyPriority {
		t.Fatalf("legacy migration strategy=%q, error=%v", group.KeyStrategy, err)
	}
	columns, err := conn.Migrator().ColumnTypes(&model.Group{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, column := range columns {
		if column.Name() == "key_strategy" {
			found = true
			if nullable, ok := column.Nullable(); !ok || nullable {
				t.Fatal("strategy column must be non-null")
			}
			if value, ok := column.DefaultValue(); !ok || value != "priority" {
				t.Fatalf("strategy column default = %q, %v", value, ok)
			}
		}
	}
	if !found {
		t.Fatal("strategy column missing")
	}
}

func TestBackupVersion5AcceptsLegacyGroupConfig(t *testing.T) {
	setupGroupDB(t)
	var dump model.DBDump
	legacy := fmt.Sprintf(`{"version":%d,"groups":[{"id":42,"name":"legacy-import","mode":"manual","relay_config":{"member_max_attempts":2}}]}`, dbDumpVersion)
	if err := json.Unmarshal([]byte(legacy), &dump); err != nil {
		t.Fatal(err)
	}
	if _, err := DBImportIncremental(context.Background(), &dump); err != nil {
		t.Fatal(err)
	}
	group, err := GroupGet(42)
	if err != nil || group.KeyStrategy != model.GroupKeyStrategyPriority || group.RelayConfig.KeyCooldownSeconds != 60 {
		t.Fatalf("legacy backup normalization failed: %+v, %v", group, err)
	}
	exported, err := DBExportAll(context.Background())
	if err != nil || exported.Version != 5 {
		t.Fatalf("backup version changed: %+v, %v", exported, err)
	}
}
