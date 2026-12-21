package op

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
)

func setupBackupTestDB(t *testing.T) {
	t.Helper()
	if err := db.InitDB("sqlite", filepath.Join(t.TempDir(), "backup.db"), false); err != nil {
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

func TestBackupExportV7AndImportV6Compat(t *testing.T) {
	setupBackupTestDB(t)
	ctx := context.Background()

	detail, err := ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{
			Name:    "backup-ch",
			BaseURL: "https://backup.invalid",
			Enabled: true,
		},
		Keys: []model.ChannelKeyConfig{
			{Name: "key-a", Key: "sk-backup-a", Enabled: true},
			{Name: "key-b", Key: "sk-backup-b", Enabled: true},
		},
		Models: []model.ChannelModelConfig{
			{Name: "gpt-5", Protocols: model.ProtocolOpenAIChatCompletion},
		},
		Grants: []model.ChannelGrantConfig{
			{ModelName: "gpt-5", KeyName: "key-a"},
			{ModelName: "gpt-5", KeyName: "key-b"},
		},
	}, ctx)
	if err != nil {
		t.Fatal(err)
	}

	// 人工撤销 key-b 的 gpt-5 授权，产生一条 channel_grant_exclusions 记录。
	detail.Grants = []model.ChannelGrantConfig{{ModelName: "gpt-5", KeyName: "key-a"}}
	if _, err := ChannelUpdate(detail, ctx); err != nil {
		t.Fatal(err)
	}

	dump, err := DBExportAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if dump.Version != dbDumpVersion {
		t.Fatalf("export version = %d, want %d", dump.Version, dbDumpVersion)
	}
	if len(dump.ChannelGrantExclusions) != 1 || dump.ChannelGrantExclusions[0].ModelName != "gpt-5" {
		t.Fatalf("exported exclusions = %+v, want 1 exclusion for gpt-5", dump.ChannelGrantExclusions)
	}

	// 切换到新库导入该 v7 备份，确认排除记录完整恢复。
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.InitDB("sqlite", filepath.Join(t.TempDir(), "restore-v7.db"), false); err != nil {
		t.Fatal(err)
	}
	if err := InitCache(); err != nil {
		t.Fatal(err)
	}
	if _, err := DBImportIncremental(ctx, dump); err != nil {
		t.Fatalf("import v7 failed: %v", err)
	}
	var restoredExclusions []model.ChannelGrantExclusion
	if err := db.GetDB().Find(&restoredExclusions).Error; err != nil {
		t.Fatal(err)
	}
	if len(restoredExclusions) != 1 || restoredExclusions[0].ModelName != "gpt-5" {
		t.Fatalf("restored exclusions = %+v, want 1 exclusion for gpt-5", restoredExclusions)
	}

	// 兼容导入 v6 备份（无 channel_grant_exclusions 字段）。
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := db.InitDB("sqlite", filepath.Join(t.TempDir(), "restore-v6.db"), false); err != nil {
		t.Fatal(err)
	}
	if err := InitCache(); err != nil {
		t.Fatal(err)
	}
	v6Dump := *dump
	v6Dump.Version = 6
	v6Dump.ChannelGrantExclusions = nil
	if _, err := DBImportIncremental(ctx, &v6Dump); err != nil {
		t.Fatalf("import v6 failed: %v", err)
	}

	// 拒绝过旧或未知的备份版本。
	for _, badVersion := range []int{5, 8} {
		bad := &model.DBDump{Version: badVersion}
		if _, err := DBImportIncremental(ctx, bad); err == nil {
			t.Fatalf("expected version %d to fail", badVersion)
		}
	}
}

func TestBackupImportNormalizesProtocolsAgainstEffectiveDBChannelAndBumpsRevision(t *testing.T) {
	setupBackupTestDB(t)
	ctx := context.Background()

	// 目标库渠道声明了 Anthropic 协议，且经过一次编辑使 revision = 2。
	detail, err := ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{
			Name:      "effective-ch",
			BaseURL:   "https://effective.invalid",
			Enabled:   true,
			Protocols: model.ProtocolAnthropicMessage,
		},
		Keys: []model.ChannelKeyConfig{
			{Name: "key-a", Key: "sk-effective-a", Enabled: true},
		},
		Models: []model.ChannelModelConfig{
			{Name: "claude-sonnet", Protocols: model.ProtocolAnthropicMessage},
		},
		Grants: []model.ChannelGrantConfig{
			{ModelName: "claude-sonnet", KeyName: "key-a"},
		},
	}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	detail.Name = "effective-ch-v2"
	detail, err = ChannelUpdate(detail, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if detail.Revision != 2 {
		t.Fatalf("expected revision=2 before import, got %d", detail.Revision)
	}

	// 构造旧备份：同一渠道 ID，备份中渠道声明为 Chat 且 revision=1，并带入一个新模型（声明为 Chat）。
	keys := ChannelKeysByChannel(detail.ID)
	dump := &model.DBDump{
		Version: 6,
		Channels: []model.Channel{{
			ID:       detail.ID,
			Revision: 1,
			ChannelConfig: model.ChannelConfig{
				Name:      "old-backup-name",
				BaseURL:   "https://old.invalid",
				Enabled:   false,
				Protocols: model.ProtocolOpenAIChatCompletion,
			},
		}},
		ChannelModels: []model.ChannelModel{{
			ID:        9001,
			ChannelID: detail.ID,
			Name:      "claude-opus",
			Protocols: model.ProtocolOpenAIChatCompletion,
		}},
		ChannelGrants: []model.ChannelGrant{{
			ID:             9002,
			ChannelModelID: 9001,
			ChannelKeyID:   keys[0].ID,
		}},
	}

	if _, err := DBImportIncremental(ctx, dump); err != nil {
		t.Fatalf("incremental import failed: %v", err)
	}

	gotDetail, err := ChannelDetailGet(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 目标库渠道声明保持 Anthropic、启用状态不被覆盖，且版本号递增为 3（绝不回退为 1）。
	if gotDetail.Protocols != model.ProtocolAnthropicMessage {
		t.Fatalf("channel protocols = %v, want Anthropic", gotDetail.Protocols)
	}
	if !gotDetail.Enabled {
		t.Fatalf("existing enabled channel was unexpectedly disabled by incremental import")
	}
	if gotDetail.Revision != 3 {
		t.Fatalf("channel revision = %d, want 3", gotDetail.Revision)
	}

	// 导入的新模型必须按目标库最终生效的 Anthropic 协议规范化，而不是保留旧备份的 Chat。
	foundOpus := false
	for _, m := range gotDetail.Models {
		if m.Name == "claude-opus" {
			foundOpus = true
			if m.Protocols != model.ProtocolAnthropicMessage {
				t.Fatalf("imported model protocols = %v, want Anthropic", m.Protocols)
			}
		}
	}
	if !foundOpus {
		t.Fatalf("imported model claude-opus missing: %+v", gotDetail.Models)
	}
}

func TestBackupImportExclusionsPrecedenceAndInvariant(t *testing.T) {
	setupBackupTestDB(t)
	ctx := context.Background()

	detail, err := ChannelCreate(&model.ChannelDetail{
		ChannelConfig: model.ChannelConfig{
			Name:    "excl-ch",
			BaseURL: "https://excl.invalid",
			Enabled: true,
		},
		Keys: []model.ChannelKeyConfig{
			{Name: "key-a", Key: "sk-excl-a", Enabled: true},
			{Name: "key-b", Key: "sk-excl-b", Enabled: true},
		},
		Models: []model.ChannelModelConfig{
			{Name: "gpt-5", Protocols: model.ProtocolOpenAIChatCompletion},
		},
		Grants: []model.ChannelGrantConfig{
			{ModelName: "gpt-5", KeyName: "key-a"},
			{ModelName: "gpt-5", KeyName: "key-b"},
		},
	}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	// 创建一个带成员的手动分组并导出旧版备份（包含 key-a 与 key-b 两个授权和分组成员）。
	var allGrants []model.ChannelGrant
	if err := db.GetDB().Find(&allGrants).Error; err != nil {
		t.Fatal(err)
	}
	if len(allGrants) != 2 {
		t.Fatalf("expected 2 grants, got %d", len(allGrants))
	}
	groupItems := make([]model.GroupItemInput, 0, len(allGrants))
	for _, g := range allGrants {
		groupItems = append(groupItems, model.GroupItemInput{ChannelGrantID: g.ID})
	}
	if _, err := GroupCreate(&model.GroupCreateRequest{Name: "g-excl", Items: groupItems}, ctx); err != nil {
		t.Fatal(err)
	}
	oldDump, err := DBExportAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	oldDump.Version = 6
	oldDump.ChannelGrantExclusions = nil

	// 用户在本地手动撤销 key-b 对 gpt-5 的授权（保留 key-a）。
	detail.Grants = []model.ChannelGrantConfig{{ModelName: "gpt-5", KeyName: "key-a"}}
	if _, err := ChannelUpdate(detail, ctx); err != nil {
		t.Fatal(err)
	}

	// 增量导入包含历史授权与对应 group_item 的旧备份：
	// 1. 本地人工排除优先，key-b 的历史授权不得被恢复；
	// 2. 指向被跳过授权的 group_item 被安全过滤，不报外键错误；
	// 3. 若旧 v7 备份带有一条与本地已恢复的 key-a 授权冲突的排除记录，本地已生效授权不被破坏。
	keys := ChannelKeysByChannel(detail.ID)
	var keyAID int
	for _, k := range keys {
		if k.Name == "key-a" {
			keyAID = k.ID
		}
	}
	oldDump.Version = 7
	oldDump.ChannelGrantExclusions = []model.ChannelGrantExclusion{{
		ChannelID:    detail.ID,
		ChannelKeyID: keyAID,
		ModelName:    "gpt-5",
	}}
	if _, err := DBImportIncremental(ctx, oldDump); err != nil {
		t.Fatalf("incremental import with exclusions failed: %v", err)
	}

	gotDetail, err := ChannelDetailGet(detail.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotDetail.Grants) != 1 || gotDetail.Grants[0].KeyName != "key-a" {
		t.Fatalf("grants after import = %+v, want only key-a", gotDetail.Grants)
	}
	var exclusions []model.ChannelGrantExclusion
	if err := db.GetDB().Find(&exclusions).Error; err != nil {
		t.Fatal(err)
	}
	if len(exclusions) != 1 || exclusions[0].ChannelKeyID == keyAID {
		t.Fatalf("exclusions invariant violated: %+v (keyAID=%d)", exclusions, keyAID)
	}
}

func TestBackupImportRejectsInvalidSettingsAndBlankModels(t *testing.T) {
	setupBackupTestDB(t)
	ctx := context.Background()

	if _, err := DBImportIncremental(ctx, &model.DBDump{
		Version: dbDumpVersion,
		Settings: []model.Setting{
			{Key: model.SettingKeyModelInfoUpdateInterval, Value: "-1"},
		},
	}); err == nil {
		t.Fatal("expected negative model_info_update_interval to be rejected")
	}

	if _, err := DBImportIncremental(ctx, &model.DBDump{
		Version: dbDumpVersion,
		Settings: []model.Setting{
			{Key: model.SettingKeyStatsSaveInterval, Value: "-5"},
		},
	}); err == nil {
		t.Fatal("expected negative stats_save_interval to be rejected")
	}

	if _, err := DBImportIncremental(ctx, &model.DBDump{
		Version: dbDumpVersion,
		ChannelModels: []model.ChannelModel{
			{ID: 1, ChannelID: 1, Name: "   ", Protocols: model.ProtocolOpenAIChatCompletion},
		},
	}); err == nil {
		t.Fatal("expected blank model name to be rejected")
	}
}
