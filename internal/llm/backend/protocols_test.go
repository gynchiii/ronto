package backend

import "github.com/gynchiii/ronto/internal/llm"

// The names each backend registers under, for the tests that build a client.
const (
	protocolLlama     llm.Protocol = "llamacpp"
	protocolBasalt    llm.Protocol = "basalt"
	protocolChat      llm.Protocol = "chat"
	protocolResponses llm.Protocol = "responses"
	protocolAnthropic llm.Protocol = "anthropic"
)
