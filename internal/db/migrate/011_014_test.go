package migrate

import (
	"path/filepath"
	"testing"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func openMigrateTestSQLite(t *testing.T, name string) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), name) + "?_pragma=foreign_keys(ON)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestMigrateLegacyV10ToCurrentPreservesProtocolsAndStats(t *testing.T) {
	db := openMigrateTestSQLite(t, "legacy_v10.db")

	type legacyChannelV10 struct {
		ID            int    `gorm:"primaryKey"`
		Name          string `gorm:"unique;not null"`
		Type          string `gorm:"not null"`
		Enabled       bool   `gorm:"default:true"`
		BaseURL       string
		Key           string
		Proxy         bool `gorm:"default:false"`
		ChannelProxy  string
		CustomHeader  string
		ParamOverride string
		MatchRegex    string
		AutoSync      bool `gorm:"default:false"`
		model.StatsMetrics
	}
	type legacyChannelModelV10 struct {
		ID        int    `gorm:"primaryKey"`
		ChannelID int    `gorm:"not null;index:idx_channel_model_name,unique"`
		Name      string `gorm:"not null;index:idx_channel_model_name,unique"`
		Source    string `gorm:"not null;default:auto"`
		model.StatsMetrics
	}
	type legacyGroupV10 struct {
		ID           int    `gorm:"primaryKey"`
		Name         string `gorm:"unique;not null"`
		AutoAddRegex string
		Mode         string `gorm:"not null;default:manual"`
		ActiveItemID int    `gorm:"not null;default:0"`
		RelayConfig  string
	}
	if err := db.Table("channels").AutoMigrate(&legacyChannelV10{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Table("channel_models").AutoMigrate(&legacyChannelModelV10{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Table("groups").AutoMigrate(&legacyGroupV10{}); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&groupItemsV8{}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO channels (id, name, type, enabled, base_url, key, input_token, request_success) VALUES
			(1, 'ch-openai', 'openai', 1, 'https://openai.invalid', 'sk-1', 100, 5),
			(2, 'ch-responses', 'openai_responses', 1, 'https://resp.invalid', 'sk-2', 200, 6),
			(3, 'ch-anthropic', 'anthropic', 1, 'https://anth.invalid', 'sk-3', 300, 7),
			(4, 'ch-gemini', 'gemini', 1, 'https://gem.invalid', 'sk-4', 400, 8),
			(5, 'ch-volc', 'volcengine', 1, 'https://volc.invalid/api/v3', 'sk-5', 500, 9)`,
		`INSERT INTO channel_models (id, channel_id, name, source, request_success) VALUES
			(1, 1, 'gpt-4o', 'manual', 11),
			(2, 2, 'gpt-5', 'auto', 12),
			(3, 3, 'claude-sonnet', 'manual', 13),
			(4, 4, 'gemini-2.5', 'auto', 14),
			(5, 5, 'doubao', 'auto', 15)`,
		`INSERT INTO groups (id, name, mode, active_item_id, relay_config) VALUES (1, 'claude', 'manual', 10, '{}')`,
		`INSERT INTO group_items (id, group_id, channel_model_id, priority) VALUES (10, 1, 3, 1)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}

	if err := migrateChannelGrants(db); err != nil {
		t.Fatalf("migration 011: %v", err)
	}
	if !hasPhysicalColumn(db, "channel_grants", "protocols") {
		t.Fatal("migration 011 did not persist channel_grants.protocols column")
	}

	if err := db.AutoMigrate(
		&model.Channel{},
		&model.ChannelKey{},
		&model.ChannelModel{},
		&model.ChannelGrant{},
		&model.Group{},
		&model.GroupItem{},
	); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	if err := migrateGrantProtocolsToModels(db); err != nil {
		t.Fatalf("migration 013: %v", err)
	}
	if err := migrateRepairMissingModelProtocols(db); err != nil {
		t.Fatalf("migration 014: %v", err)
	}

	if hasPhysicalColumn(db, "channel_grants", "protocols") {
		t.Fatal("channel_grants.protocols should be dropped after migration 013")
	}

	var models []model.ChannelModel
	if err := db.Order("id ASC").Find(&models).Error; err != nil {
		t.Fatal(err)
	}
	wantProtocols := map[int]model.Protocol{
		1: model.ProtocolOpenAIChatCompletion,
		2: model.ProtocolOpenAIResponse,
		3: model.ProtocolAnthropicMessage,
		4: model.ProtocolOpenAIChatCompletion,
		5: model.ProtocolOpenAIChatCompletion,
	}
	if len(models) != len(wantProtocols) {
		t.Fatalf("models count = %d, want %d: %+v", len(models), len(wantProtocols), models)
	}
	for _, m := range models {
		if m.Protocols != wantProtocols[m.ID] {
			t.Fatalf("model %d (%s) protocols = %d, want %d", m.ID, m.Name, m.Protocols, wantProtocols[m.ID])
		}
		if m.RequestSuccess != int64(10+m.ID) {
			t.Fatalf("model %d stats lost: request_success=%d", m.ID, m.RequestSuccess)
		}
	}

	var volc model.Channel
	if err := db.First(&volc, 5).Error; err != nil {
		t.Fatal(err)
	}
	if volc.OpenAIChatCompletionPath != "/chat/completions" || volc.OpenAIResponsePath != "/responses" || volc.AnthropicMessagePath != "/messages" {
		t.Fatalf("volcengine paths = %q, %q, %q", volc.OpenAIChatCompletionPath, volc.OpenAIResponsePath, volc.AnthropicMessagePath)
	}
	if volc.InputToken != 500 || volc.RequestSuccess != 9 {
		t.Fatalf("channel stats lost: %+v", volc.StatsMetrics)
	}

	var group model.Group
	if err := db.Preload("Items").First(&group, 1).Error; err != nil {
		t.Fatal(err)
	}
	if group.ActiveItemID != 10 || len(group.Items) != 1 || group.Items[0].ID != 10 {
		t.Fatalf("group migration lost items or active selection: %+v", group)
	}
}

func TestMigrateLegacyV1313UpgradeMergesGrantProtocols(t *testing.T) {
	db := openMigrateTestSQLite(t, "legacy_v1313.db")

	type legacyChannelV13 struct {
		ID                       int           `gorm:"primaryKey"`
		Name                     string        `gorm:"unique;not null"`
		Dialect                  model.Dialect `gorm:"not null;default:generic"`
		Enabled                  bool          `gorm:"default:true"`
		BaseURL                  string
		OpenAIChatCompletionPath string `gorm:"column:openai_chat_completion_path;default:/v1/chat/completions"`
		OpenAIResponsePath       string `gorm:"column:openai_response_path;default:/v1/responses"`
		AnthropicMessagePath     string `gorm:"column:anthropic_message_path;default:/v1/messages"`
		Proxy                    bool   `gorm:"default:false"`
		ChannelProxy             string
		CustomHeader             []model.CustomHeader `gorm:"serializer:json"`
		ParamOverride            string
		MatchRegex               string
		Keys                     []channelKeysV11 `gorm:"foreignKey:ChannelID;constraint:OnDelete:CASCADE"`
		Models                   []struct {
			ID        int    `gorm:"primaryKey"`
			ChannelID int    `gorm:"not null;index:idx_channel_model,unique"`
			Name      string `gorm:"not null;index:idx_channel_model,unique"`
			model.StatsMetrics
		} `gorm:"foreignKey:ChannelID;constraint:OnDelete:CASCADE"`
		model.StatsMetrics
	}
	type legacyModelV13 struct {
		ID        int    `gorm:"primaryKey"`
		ChannelID int    `gorm:"not null;index:idx_channel_model,unique"`
		Name      string `gorm:"not null;index:idx_channel_model,unique"`
		model.StatsMetrics
	}
	if err := db.Table("channels").AutoMigrate(&legacyChannelV13{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Table("channel_models").AutoMigrate(&legacyModelV13{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().CreateTable(&channelKeysV11{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().CreateConstraint(&model.Channel{}, "Keys"); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().CreateConstraint(&model.Channel{}, "Models"); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().CreateTable(&channelGrantsV11{}); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO channels (id, name, dialect, enabled, base_url) VALUES (1, 'mix', 'generic', 1, 'https://mix.invalid')`,
		`INSERT INTO channel_keys (id, channel_id, name, key, enabled) VALUES (1, 1, 'k1', 'sk-1', 1), (2, 1, 'k2', 'sk-2', 1)`,
		`INSERT INTO channel_models (id, channel_id, name) VALUES (1, 1, 'gpt-5'), (2, 1, 'claude')`,
		`INSERT INTO channel_grants (id, channel_model_id, channel_key_id, protocols) VALUES (1, 1, 1, 2), (2, 1, 2, 4), (3, 2, 1, 8)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}

	if err := db.AutoMigrate(
		&model.Channel{},
		&model.ChannelKey{},
		&model.ChannelModel{},
		&model.ChannelGrant{},
	); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	if err := migrateGrantProtocolsToModels(db); err != nil {
		t.Fatalf("migration 013: %v", err)
	}
	if err := migrateRepairMissingModelProtocols(db); err != nil {
		t.Fatalf("migration 014: %v", err)
	}

	var models []model.ChannelModel
	if err := db.Order("id ASC").Find(&models).Error; err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].Protocols != (model.ProtocolOpenAIChatCompletion|model.ProtocolOpenAIResponse) || models[1].Protocols != model.ProtocolAnthropicMessage {
		t.Fatalf("v0.13.13 upgraded protocols = %+v", models)
	}
}

func TestMigrate015SeedsConservativeLegacyExclusions(t *testing.T) {
	db := openMigrateTestSQLite(t, "legacy_exclusions_015.db")
	if err := db.AutoMigrate(
		&model.Channel{},
		&model.ChannelKey{},
		&model.ChannelModel{},
		&model.ChannelGrant{},
		&model.ChannelGrantExclusion{},
	); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`INSERT INTO channels (id, revision, name, dialect, protocols, enabled, base_url) VALUES (1, 1, 'ch', 'generic', 0, 1, 'https://ch.invalid')`,
		`INSERT INTO channel_keys (id, channel_id, name, key, enabled) VALUES (1, 1, 'k1', 'sk-1', 1), (2, 1, 'k2', 'sk-2', 1)`,
		`INSERT INTO channel_models (id, channel_id, name, protocols) VALUES (1, 1, 'm1', 2), (2, 1, 'm2', 2)`,
		`INSERT INTO channel_grants (id, channel_model_id, channel_key_id) VALUES (1, 1, 1), (2, 2, 1), (3, 2, 2)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}

	for run := 0; run < 2; run++ {
		if err := migrateSeedLegacyGrantExclusions(db); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}

	var exclusions []model.ChannelGrantExclusion
	if err := db.Order("id ASC").Find(&exclusions).Error; err != nil {
		t.Fatal(err)
	}
	if len(exclusions) != 1 || exclusions[0].ChannelID != 1 || exclusions[0].ChannelKeyID != 2 || exclusions[0].ModelName != "m1" {
		t.Fatalf("legacy exclusions = %+v, want only (channel=1, key=2, model=m1)", exclusions)
	}
}

func TestMigrate014RepairsBrokenUpgradeAndIsIdempotent(t *testing.T) {
	t.Run("repairs declared and leaves unrecoverable zero", func(t *testing.T) {
		db := openMigrateTestSQLite(t, "broken_no_grant_col.db")
		if err := db.AutoMigrate(&model.Channel{}, &model.ChannelKey{}, &model.ChannelModel{}, &model.ChannelGrant{}); err != nil {
			t.Fatal(err)
		}
		for _, stmt := range []string{
			`INSERT INTO channels (id, name, dialect, protocols, enabled, base_url) VALUES
				(1, 'already-valid', 'generic', 0, 1, 'https://a.invalid'),
				(2, 'declared-chat', 'generic', 2, 1, 'https://b.invalid'),
				(3, 'lost-protocol', 'generic', 0, 1, 'https://c.invalid')`,
			`INSERT INTO channel_models (id, channel_id, name, protocols) VALUES
				(1, 1, 'gpt-4o', 8),
				(2, 2, 'gpt-chat', 0),
				(3, 3, 'claude-unknown', 0)`,
		} {
			if err := db.Exec(stmt).Error; err != nil {
				t.Fatal(err)
			}
		}

		for run := 0; run < 2; run++ {
			if err := migrateRepairMissingModelProtocols(db); err != nil {
				t.Fatalf("run %d: %v", run, err)
			}
		}

		var models []model.ChannelModel
		if err := db.Order("id ASC").Find(&models).Error; err != nil {
			t.Fatal(err)
		}
		want := []model.Protocol{
			model.ProtocolAnthropicMessage,     // 保留原有有效协议
			model.ProtocolOpenAIChatCompletion, // 使用渠道显式声明
			0,                                  // 无法还原时不猜默认值
		}
		for i, m := range models {
			if m.Protocols != want[i] {
				t.Fatalf("model %d protocols = %d, want %d", m.ID, m.Protocols, want[i])
			}
		}
	})

	t.Run("merges leftover channel_grants protocols column", func(t *testing.T) {
		db := openMigrateTestSQLite(t, "broken_with_grant_col.db")
		for _, stmt := range []string{
			`CREATE TABLE channels (id integer PRIMARY KEY, name text NOT NULL, protocols integer NOT NULL DEFAULT 0)`,
			`CREATE TABLE channel_models (id integer PRIMARY KEY, channel_id integer NOT NULL, name text NOT NULL, protocols integer NOT NULL DEFAULT 0)`,
			`CREATE TABLE channel_grants (id integer PRIMARY KEY, channel_model_id integer NOT NULL, channel_key_id integer NOT NULL, protocols integer NOT NULL DEFAULT 0)`,
			`INSERT INTO channels (id, name, protocols) VALUES (1, 'auto-ch', 0), (2, 'declared-ch', 2)`,
			`INSERT INTO channel_models (id, channel_id, name, protocols) VALUES (1, 1, 'm-leftover', 0), (2, 2, 'm-declared', 0)`,
			`INSERT INTO channel_grants (id, channel_model_id, channel_key_id, protocols) VALUES (1, 1, 1, 2), (2, 1, 2, 8), (3, 2, 1, 4)`,
		} {
			if err := db.Exec(stmt).Error; err != nil {
				t.Fatal(err)
			}
		}

		if err := migrateRepairMissingModelProtocols(db); err != nil {
			t.Fatal(err)
		}
		if hasPhysicalColumn(db, "channel_grants", "protocols") {
			t.Fatal("leftover channel_grants.protocols was not dropped")
		}
		type row struct {
			ID        int
			Protocols model.Protocol
		}
		var rows []row
		if err := db.Table("channel_models").Select("id, protocols").Order("id ASC").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if len(rows) != 2 || rows[0].Protocols != (model.ProtocolOpenAIChatCompletion|model.ProtocolAnthropicMessage) || rows[1].Protocols != model.ProtocolOpenAIChatCompletion {
			t.Fatalf("repaired protocols = %+v", rows)
		}
	})
}
