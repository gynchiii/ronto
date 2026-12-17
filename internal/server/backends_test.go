package server

// The protocols register themselves with llm when their package loads, which
// in the binary is main's doing.
import _ "github.com/gynchiii/ronto/internal/llm/backend"
