package cdc

type Config struct {
}

type Engine struct {
	cfg *Config
}

func (e *Engine) SetConfig(cfg *Config) error {

	return nil
}
