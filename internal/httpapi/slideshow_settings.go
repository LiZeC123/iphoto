package httpapi

import (
	"fmt"
	"strconv"
)

const (
	slideshowFastSetting = "browse_slideshow_fast_ms"
	slideshowSlowSetting = "browse_slideshow_slow_ms"
	slideshowDefaultFast = 1000
	slideshowDefaultSlow = 2000
	slideshowMinDelayMs  = 100
	slideshowMaxDelayMs  = 60000
	slideshowDelayStepMs = 100
)

func hasSlideshowSettings(body map[string]string) bool {
	_, hasFast := body[slideshowFastSetting]
	_, hasSlow := body[slideshowSlowSetting]
	return hasFast || hasSlow
}

func parseSlideshowSetting(raw string) (int, error) {
	value, err := strconv.Atoi(raw)
	if err != nil || value < slideshowMinDelayMs || value > slideshowMaxDelayMs ||
		value%slideshowDelayStepMs != 0 {
		return 0, fmt.Errorf("必须是 0.1–60.0 秒之间、以 0.1 秒为步长的值")
	}
	return value, nil
}

// validateSlideshowSettingsUpdate 校验本次设置更新中涉及的快速/慢速两档。
// 只提交其中一档时，另一档使用数据库中的当前值；缺失或损坏的旧值回退默认值。
func validateSlideshowSettingsUpdate(existing, update map[string]string) error {
	if !hasSlideshowSettings(update) {
		return nil
	}
	fast, err := effectiveSlideshowValue(existing, update, slideshowFastSetting, slideshowDefaultFast, "快速档")
	if err != nil {
		return err
	}
	slow, err := effectiveSlideshowValue(existing, update, slideshowSlowSetting, slideshowDefaultSlow, "慢速档")
	if err != nil {
		return err
	}
	if fast >= slow {
		return fmt.Errorf("快速档必须小于慢速档")
	}
	return nil
}

func effectiveSlideshowValue(
	existing, update map[string]string, key string, fallback int, label string,
) (int, error) {
	if raw, ok := update[key]; ok {
		value, err := parseSlideshowSetting(raw)
		if err != nil {
			return 0, fmt.Errorf("%s%s", label, err.Error())
		}
		return value, nil
	}
	if raw, ok := existing[key]; ok {
		if value, err := parseSlideshowSetting(raw); err == nil {
			return value, nil
		}
	}
	return fallback, nil
}
