package engine

// ConfigOption describes a setting supported by the active provider.
type ConfigOption struct {
	ID, Name, CurrentValue string
	Options                []ConfigValue
}

type ConfigValue struct {
	Value, Name, Description string
}
