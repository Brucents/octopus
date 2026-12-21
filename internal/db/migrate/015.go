package migrate

import (
	"fmt"

	"gorm.io/gorm"
)

func init() {
	RegisterAfterAutoMigration(Migration{
		Version: 15,
		Up:      migrateSeedLegacyGrantExclusions,
	})
}

// migrateSeedLegacyGrantExclusions 为升级前的存量渠道执行保守策略:
// 存量凭据与存量模型之间原本缺失的授权无法区分是人工撤销还是未探测,
// 统一写入 channel_grant_exclusions 保持原状, 允许用户后续在编辑页显式恢复;
// 升级后新增的凭据与新增模型不受影响, 继续正常自动发现并授权。
func migrateSeedLegacyGrantExclusions(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("db is nil")
	}
	for _, table := range []string{"channel_grant_exclusions", "channel_keys", "channel_models", "channel_grants"} {
		if !db.Migrator().HasTable(table) {
			return nil
		}
	}
	const query = `
INSERT INTO channel_grant_exclusions (channel_id, channel_key_id, model_name)
SELECT k.channel_id, k.id, m.name
FROM channel_keys AS k
JOIN channel_models AS m ON m.channel_id = k.channel_id
LEFT JOIN channel_grants AS g ON g.channel_key_id = k.id AND g.channel_model_id = m.id
WHERE g.id IS NULL
  AND TRIM(m.name) <> ''
  AND NOT EXISTS (
      SELECT 1
      FROM channel_grant_exclusions AS e
      WHERE e.channel_id = k.channel_id
        AND e.channel_key_id = k.id
        AND e.model_name = m.name
  )`
	if err := db.Exec(query).Error; err != nil {
		return fmt.Errorf("failed to seed legacy channel grant exclusions: %w", err)
	}
	return nil
}
