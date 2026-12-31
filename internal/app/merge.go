package app

// mergeConfig merges nested mappings and appends lists without modifying its inputs.
func mergeConfig(base, override map[string]any) map[string]any {
	result := make(map[string]any, len(base)+len(override))
	for key, value := range base {
		result[key] = cloneConfigValue(value)
	}
	for key, value := range override {
		if incoming, ok := value.(map[string]any); ok {
			if existing, ok := result[key].(map[string]any); ok {
				result[key] = mergeConfig(existing, incoming)
				continue
			}
		}
		if incoming, ok := value.([]any); ok {
			if existing, ok := result[key].([]any); ok {
				combined := make([]any, 0, len(existing)+len(incoming))
				combined = append(combined, existing...)
				for _, item := range incoming {
					combined = append(combined, cloneConfigValue(item))
				}
				result[key] = combined
				continue
			}
		}
		result[key] = cloneConfigValue(value)
	}

	return result
}

func cloneConfigValue(value any) any {
	switch value := value.(type) {
	case map[string]any:
		return mergeConfig(value, nil)
	case []any:
		copy := make([]any, len(value))
		for i, item := range value {
			copy[i] = cloneConfigValue(item)
		}
		return copy
	default:
		return value
	}
}
