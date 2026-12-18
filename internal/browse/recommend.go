// Package browse 实现相册浏览页使用的抽样与推荐策略。
package browse

import (
	"math"
	"math/rand"
	"time"

	"iphoto/internal/store"
)

// NeverVisitedWeight 是未访问相册的固定高权重。它极大但不绝对优先：
// 最终仍由同一个加权抽样公式决定，从未访问不是硬筛选条件。
const NeverVisitedWeight = 1_000_000.0

// RandomAlbums 等概率、不放回地返回至多 k 个相册。
func RandomAlbums(albums []store.Album, k int, rng *rand.Rand) []store.Album {
	pool := append([]store.Album(nil), albums...)
	rng.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	if k < 0 {
		k = 0
	}
	if k > len(pool) {
		k = len(pool)
	}
	return pool[:k]
}

// RecommendedAlbums 按“15% 收藏、85% 非收藏”的目标配额抽取相册。
// 收藏配额的小数部分按概率上取整；任一池不足时用另一池补足。
func RecommendedAlbums(albums []store.Album, k int, now time.Time, rng *rand.Rand) []store.Album {
	if k <= 0 || len(albums) == 0 {
		return []store.Album{}
	}
	if k > len(albums) {
		k = len(albums)
	}
	favorites := make([]store.Album, 0)
	ordinary := make([]store.Album, 0)
	for _, album := range albums {
		if album.Favorite {
			favorites = append(favorites, album)
		} else {
			ordinary = append(ordinary, album)
		}
	}
	rng.Shuffle(len(favorites), func(i, j int) { favorites[i], favorites[j] = favorites[j], favorites[i] })

	quota := favoriteQuota(k, rng)
	takeFavorites := quota
	if takeFavorites > len(favorites) {
		takeFavorites = len(favorites)
	}
	selected := append([]store.Album(nil), favorites[:takeFavorites]...)
	remainingFavorites := append([]store.Album(nil), favorites[takeFavorites:]...)

	need := k - len(selected)
	fromOrdinary := weightedWithoutReplacement(ordinary, need, now, rng)
	selected = append(selected, fromOrdinary...)
	ordinaryTaken := make(map[int64]bool, len(fromOrdinary))
	for _, album := range fromOrdinary {
		ordinaryTaken[album.ID] = true
	}
	ordinaryLeft := ordinary[:0]
	for _, album := range ordinary {
		if !ordinaryTaken[album.ID] {
			ordinaryLeft = append(ordinaryLeft, album)
		}
	}

	// 非收藏不够时，用剩余收藏补足。收藏不够的短缺已在上面自然落入
	// “非收藏加权抽取 K - len(selected)”中。
	if len(selected) < k {
		need = k - len(selected)
		if need > len(remainingFavorites) {
			need = len(remainingFavorites)
		}
		selected = append(selected, remainingFavorites[:need]...)
	}
	// 最后兜底（正常情况下不需要）：仍不足时，从没抽中的普通相册等概率补。
	if len(selected) < k {
		need = k - len(selected)
		if need > len(ordinaryLeft) {
			need = len(ordinaryLeft)
		}
		rng.Shuffle(len(ordinaryLeft), func(i, j int) {
			ordinaryLeft[i], ordinaryLeft[j] = ordinaryLeft[j], ordinaryLeft[i]
		})
		selected = append(selected, ordinaryLeft[:need]...)
	}
	rng.Shuffle(len(selected), func(i, j int) { selected[i], selected[j] = selected[j], selected[i] })
	return selected
}

func favoriteQuota(k int, rng *rand.Rand) int {
	base := k * 15
	whole := base / 100
	remainder := base % 100
	if remainder > 0 && rng.Intn(100) < remainder {
		whole++
	}
	return whole
}

func albumWeight(album store.Album, now time.Time) float64 {
	if album.VisitCount <= 0 || album.LastVisitedAt == nil {
		return NeverVisitedWeight
	}
	visitedAt, err := time.ParseInLocation(store.TimeLayout, *album.LastVisitedAt, time.Local)
	if err != nil {
		// 历史数据异常时按“刚访问过”处理，仍可被其他因素拉开差距。
		visitedAt = now
	}
	days := now.Sub(visitedAt).Hours() / 24
	if days < 0 {
		days = 0
	}
	// 访问次数越少权重越大；离上次访问越久权重越大。
	return (1 + math.Log1p(days)) / float64(album.VisitCount)
}

// weightedWithoutReplacement 在每一轮都按剩余候选的权重总和做一次加权抽取。
func weightedWithoutReplacement(
	pool []store.Album, limit int, now time.Time, rng *rand.Rand,
) []store.Album {
	if limit <= 0 || len(pool) == 0 {
		return []store.Album{}
	}
	if limit > len(pool) {
		limit = len(pool)
	}
	remaining := append([]store.Album(nil), pool...)
	weights := make([]float64, len(remaining))
	total := 0.0
	for i, album := range remaining {
		weights[i] = albumWeight(album, now)
		if weights[i] < 0 || math.IsNaN(weights[i]) || math.IsInf(weights[i], 0) {
			weights[i] = 0
		}
		total += weights[i]
	}
	out := make([]store.Album, 0, limit)
	for len(out) < limit && len(remaining) > 0 {
		pick := 0
		if total > 0 {
			r := rng.Float64() * total
			acc := 0.0
			pick = len(remaining) - 1
			for i, weight := range weights {
				acc += weight
				if r < acc {
					pick = i
					break
				}
			}
		} else {
			pick = rng.Intn(len(remaining))
		}
		out = append(out, remaining[pick])
		total -= weights[pick]
		remaining = append(remaining[:pick], remaining[pick+1:]...)
		weights = append(weights[:pick], weights[pick+1:]...)
	}
	return out
}
