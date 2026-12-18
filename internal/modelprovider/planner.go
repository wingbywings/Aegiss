package modelprovider

import (
	"fmt"
	"os"
	"strings"

	"github.com/Autumn-27/norma/llm"
	"github.com/wingbywings/Aegiss/llmhttp"
)

// PlannerFromEnv only enables model calls when the operator names a provider.
func PlannerFromEnv() (llm.Provider, string, error) {
	return plannerFromPrefix(os.Getenv, "AEGISS_LLM", false, false)
}

// PlannerFromPrefix configures a single-attempt provider for the metered chain.
func PlannerFromPrefix(prefix string, separateKey bool) (llm.Provider, string, error) {
	return plannerFromPrefix(os.Getenv, prefix, separateKey, true)
}

// Planner uses the resolved key for a specific runtime snapshot.
func Planner(lookup func(string) string, prefix string, singleAttempt bool) (llm.Provider, string, error) {
	return plannerFromPrefix(lookup, prefix, true, singleAttempt)
}

func plannerFromPrefix(lookup func(string) string, prefix string, separateKey, singleAttempt bool) (llm.Provider, string, error) {
	cfg, err := plannerConfig(lookup, prefix, separateKey, singleAttempt)
	if err != nil || cfg.Format == "" {
		return nil, "", err
	}
	p, err := cfg.NewProvider()
	return p, cfg.Model, err
}

// InstanceConfig resolves the same defaults and credentials as Planner.
func InstanceConfig(lookup func(string) string, prefix string) (Config, error) {
	return plannerConfig(lookup, prefix, true, true)
}

func plannerConfig(lookup func(string) string, prefix string, separateKey, singleAttempt bool) (Config, error) {
	format := llm.Format(strings.TrimSpace(lookup(prefix + "_PROVIDER")))
	if format == "" {
		return Config{}, nil
	}
	cfg := Config{
		Format:           format,
		BaseURL:          lookup(prefix + "_BASE_URL"),
		Model:            strings.TrimSpace(lookup(prefix + "_MODEL")),
		Proxy:            lookup(prefix + "_PROXY"),
		ThinkingType:     lookup(prefix + "_THINKING_TYPE"),
		ReasoningEffort:  lookup(prefix + "_REASONING_EFFORT"),
		MaxTokensField:   lookup(prefix + "_MAX_TOKENS_FIELD"),
		SessionHeaderKey: lookup(prefix + "_SESSION_HEADER_KEY"),
		Stream:           true,
		SingleAttempt:    singleAttempt,
	}

	var key, defaultModel string
	switch format {
	case llm.FormatOpenAI:
		key, defaultModel = "OPENAI_API_KEY", "gpt-4o"
	case llm.FormatOpenAIResponses:
		key, defaultModel = "OPENAI_API_KEY", "gpt-5"
	case llm.FormatAnthropic:
		key, defaultModel = "ANTHROPIC_API_KEY", "claude-opus-4-8"
	case FormatGemini:
		key, defaultModel = "GEMINI_API_KEY", DefaultGeminiModel
	default:
		return Config{}, fmt.Errorf("unsupported planner provider %q", format)
	}
	// Resolve norma's environment defaults here so they get the same
	// normalization as explicit instance settings.
	if cfg.BaseURL == "" && format != FormatGemini {
		cfg.BaseURL = os.Getenv(strings.TrimSuffix(key, "_API_KEY") + "_BASE_URL")
	}
	cfg.BaseURL = llmhttp.NormalizeBaseURL(cfg.BaseURL)
	if separateKey {
		key = prefix + "_API_KEY"
	}
	cfg.APIKey = lookup(key)
	if !separateKey && format == FormatGemini && cfg.APIKey == "" {
		cfg.APIKey = lookup("GOOGLE_API_KEY")
	}
	if cfg.APIKey == "" {
		return Config{}, fmt.Errorf("configured planner requires %s", key)
	}
	if cfg.Model == "" {
		cfg.Model = defaultModel
	}
	return cfg, nil
}
