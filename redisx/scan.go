package redisx

import (
	"context"
	"errors"

	goredis "github.com/redis/go-redis/v9"
)

// ScanAndUnlink 使用流式 SCAN 配合分批 UNLINK 安全清理匹配键，避免 KEYS * 阻塞主线程与大 HashSet OOM。
// 若 client 为 *goredis.ClusterClient，则通过 ForEachMaster 在各主节点独立扫描删除。
// maxKeys <= 0 表示不设单次总量上限（仍按 batchSize 流式分批执行）。
func ScanAndUnlink(ctx context.Context, client goredis.UniversalClient, pattern string, batchSize int64, maxKeys int) (int64, error) {
	if client == nil {
		return 0, errors.New("redisx: nil redis client")
	}
	if pattern == "" {
		return 0, errors.New("redisx: empty scan pattern")
	}
	if batchSize <= 0 {
		batchSize = 200
	}

	if cluster, ok := client.(*goredis.ClusterClient); ok {
		var total int64
		err := cluster.ForEachMaster(ctx, func(mCtx context.Context, master *goredis.Client) error {
			n, err := scanAndUnlinkSingle(mCtx, master, pattern, batchSize, maxKeys)
			total += n
			return err
		})
		return total, err
	}
	return scanAndUnlinkSingle(ctx, client, pattern, batchSize, maxKeys)
}

func scanAndUnlinkSingle(ctx context.Context, client goredis.Cmdable, pattern string, batchSize int64, maxKeys int) (int64, error) {
	var (
		cursor  uint64
		deleted int64
		batch   = make([]string, 0, batchSize)
	)
	for {
		keys, next, err := client.Scan(ctx, cursor, pattern, batchSize).Result()
		if err != nil {
			return deleted, err
		}
		for _, k := range keys {
			batch = append(batch, k)
			if int64(len(batch)) >= batchSize || (maxKeys > 0 && deleted+int64(len(batch)) >= int64(maxKeys)) {
				n, err := client.Unlink(ctx, batch...).Result()
				deleted += n
				batch = batch[:0]
				if err != nil {
					return deleted, err
				}
				if maxKeys > 0 && deleted >= int64(maxKeys) {
					return deleted, nil
				}
			}
		}
		if next == 0 {
			break
		}
		cursor = next
	}
	if len(batch) > 0 {
		n, err := client.Unlink(ctx, batch...).Result()
		deleted += n
		if err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}
