package migrate

import (
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestMigrateGrantProtocolsToModels(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TABLE channel_models (id integer PRIMARY KEY, channel_id integer NOT NULL, name text NOT NULL, protocols integer NOT NULL DEFAULT 0)`,
		`CREATE TABLE channel_grants (id integer PRIMARY KEY, channel_model_id integer NOT NULL, channel_key_id integer NOT NULL, protocols integer NOT NULL)`,
		`INSERT INTO channel_models (id, channel_id, name, protocols) VALUES (1, 1, 'gpt-5', 0), (2, 1, 'claude', 0), (3, 1, 'gemini', 0)`,
		`INSERT INTO channel_grants (id, channel_model_id, channel_key_id, protocols) VALUES (1, 1, 1, 4), (2, 1, 2, 8), (3, 2, 1, 16)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}

	if err := migrateGrantProtocolsToModels(db); err != nil {
		t.Fatal(err)
	}

	type modelRow struct {
		ID        int
		Protocols int
	}
	rows := []modelRow{}
	if err := db.Table("channel_models").Select("id, protocols").Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	want := []int{12, 16, 4}
	if len(rows) != len(want) {
		t.Fatalf("models = %+v", rows)
	}
	for i, row := range rows {
		if row.Protocols != want[i] {
			t.Fatalf("model %d protocols = %d, want %d", row.ID, row.Protocols, want[i])
		}
	}
	if hasPhysicalColumn(db, "channel_grants", "protocols") {
		t.Fatal("channel_grants.protocols was not dropped")
	}

	// 新库没有旧列时迁移应为空操作, 可重复执行。
	if err := migrateGrantProtocolsToModels(db); err != nil {
		t.Fatal(err)
	}
}
