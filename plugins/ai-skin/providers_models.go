package main

import (
	"context"
	"strings"
	"time"

	"github.com/WishingSkin/plugins/shared/airelay"
)

const maxUpstreamModelsReturned = airelay.MaxUpstreamModelsReturned

func normalizeOpenAIModelsURL(rawURL string) string {
	return airelay.NormalizeOpenAIModelsURL(rawURL)
}

func normalizeAnthropicModelsURL(rawURL string) string {
	return airelay.NormalizeAnthropicModelsURL(rawURL)
}

func normalizeGeminiModelsURL(rawURL string) string {
	return airelay.NormalizeGeminiModelsURL(rawURL)
}

func parseModelsListJSON(bodyBytes []byte) ([]string, error) {
	return airelay.ParseModelsListJSON(bodyBytes)
}

func fetchUpstreamModels(ctx context.Context, rawURL, apiKey, configuredFormat string, isImageTarget, allowPrivate, strictPublic bool, timeout time.Duration) ([]string, error) {
	var resolvedFormat string
	if isImageTarget {
		switch resolveImageFormat(configuredFormat, rawURL) {
		case imageFormatGemini:
			resolvedFormat = "gemini"
		default:
			resolvedFormat = "openai"
		}
	} else {
		switch resolveLLMFormat(configuredFormat, rawURL) {
		case llmFormatAnthropic:
			resolvedFormat = "anthropic"
		case llmFormatGemini:
			resolvedFormat = "gemini"
		default:
			resolvedFormat = "openai"
		}
	}
	if timeout <= 0 || timeout > 25*time.Second {
		timeout = 25 * time.Second
	}
	models, err := airelay.FetchUpstreamModels(ctx, rawURL, strings.TrimSpace(apiKey), resolvedFormat, airelay.ClientOptions{
		AllowPrivate:         allowPrivate,
		StrictPublicHTTPS:    strictPublic,
		AllowLoopbackForTest: allowBYOKLoopbackForTest,
		Timeout:              timeout,
	})
	return models, err
}
