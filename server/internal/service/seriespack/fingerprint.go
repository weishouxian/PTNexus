package seriespack

import (
	"sort"
	"strconv"
	"strings"
)

// 文件级指纹：同一份压制产出的文件，在不同种子（分集 / 合集）里文件名与字节数都一致。
// 集号集合只能说明「看起来是同一季的同一批集」，指纹命中才能确认「确实是同一批文件」，
// 因此判定顺序是：先用集号集合筛出候选合集，再用指纹确认同源。

// File 是种子内单个文件的指纹素材。
type File struct {
	// Name 为文件名（不含目录），比较时统一小写。
	Name string
	// Size 为字节数。
	Size int64
}

// Fingerprint 生成单文件指纹：文件名小写 + 字节数。
// 参数/返回：name 为文件名，size 为字节数；返回指纹串，参数无效时返回空串。
// 副作用：无。
func Fingerprint(name string, size int64) string {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" || size <= 0 {
		return ""
	}
	return trimmed + "|" + strconv.FormatInt(size, 10)
}

// Fingerprints 把文件列表转成指纹集合（自动去重、剔除无效项）。
// 参数/返回：files 为文件列表；返回指纹集合。
// 副作用：无。
func Fingerprints(files []File) map[string]struct{} {
	result := make(map[string]struct{}, len(files))
	for _, file := range files {
		fingerprint := Fingerprint(file.Name, file.Size)
		if fingerprint == "" {
			continue
		}
		result[fingerprint] = struct{}{}
	}
	return result
}

// Overlap 统计子集在全集里的指纹命中数。
// 参数/返回：subset 为待验证的文件集合（通常是待删分集种子），superset 为候选合集的文件列表；
// 返回 (命中数, 子集有效文件数, 命中率)。子集为空时命中率返回 0。
// 副作用：无。
func Overlap(subset, superset []File) (matched int, total int, ratio float64) {
	pool := Fingerprints(superset)
	if len(pool) == 0 {
		return 0, 0, 0
	}
	subsetSet := Fingerprints(subset)
	total = len(subsetSet)
	if total == 0 {
		return 0, 0, 0
	}
	for fingerprint := range subsetSet {
		if _, ok := pool[fingerprint]; ok {
			matched++
		}
	}
	return matched, total, float64(matched) / float64(total)
}

// SortedFingerprints 返回排序后的指纹列表，用于日志与调试输出。
// 参数/返回：files 为文件列表；返回升序指纹切片（最多 limit 条，limit<=0 表示不限）。
// 副作用：无。
func SortedFingerprints(files []File, limit int) []string {
	pool := Fingerprints(files)
	result := make([]string, 0, len(pool))
	for fingerprint := range pool {
		result = append(result, fingerprint)
	}
	sort.Strings(result)
	if limit > 0 && len(result) > limit {
		return result[:limit]
	}
	return result
}
