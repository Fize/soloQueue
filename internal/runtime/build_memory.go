package runtime

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/xiaobaitu/soloqueue/internal/infra/db"
	"github.com/xiaobaitu/soloqueue/internal/infra/logger"
	"github.com/xiaobaitu/soloqueue/internal/memory/conversation"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine/embedding"
	"github.com/xiaobaitu/soloqueue/internal/memory/engine/vectorstore"
)

// buildMemory initializes the storage layer: shared SQLite, short-term memory,
// and the memory engine (BM25 + KG + optional vector embedding).
func (bc *buildContext) buildMemory() error {
	// Short-term Memory Manager
	bc.memoryMgr = conversation.NewManager(bc.memoryDir, bc.llmClient, bc.background.ProviderID, bc.background.Model, bc.log)

	// Shared SQLite DB (already opened in buildMemory() or opened now)
	embStart := time.Now()
	if bc.sharedDB == nil {
		sharedDBPath := filepath.Join(bc.workDir, "soloqueue.db")
		sharedDB, sharedDBErr := db.Open(sharedDBPath)
		if sharedDBErr != nil {
			return fmt.Errorf("open shared sqlite db: %w", sharedDBErr)
		}
		bc.sharedDB = sharedDB
		bc.log.Debug(logger.CatApp, "build: sqlite opened", "duration", time.Since(embStart).String())
	}

	// Memory Engine
	bc.buildMemoryEngine()

	return nil
}

// buildMemoryEngine creates the memory engine with the configured embedding provider.
func (bc *buildContext) buildMemoryEngine() {
	cfg := bc.settings.Embedding

	var emb embedding.Embedder
	var vecStore vectorstore.VectorStore

	provider := vectorConfiguration(cfg).Provider

	switch provider {
	case "openai":
		emb = bc.createOpenAIEmbedder()
	case "onnx":
	// Managed local model is prepared asynchronously below.
	case "none", "":
		// No embedding — pure BM25 + KG
	default:
		bc.log.Warn(logger.CatApp, "build: unknown embedding provider, falling back to none",
			"provider", provider)
	}

	if emb != nil {
		vecStore = vectorstore.NewSQLiteStoreFromDB(bc.sharedDB.DB, &bc.sharedDB.WMu,
			vectorstore.WithTableName("mem_vec"),
			vectorstore.WithLogger(bc.log),
		)
	}

	start := time.Now()
	bc.memoryEngine = engine.New(bc.sharedDB.DB, &bc.sharedDB.WMu, emb, vecStore, bc.log)
	bc.embeddingManager = engine.NewVectorManager(bc.sharedDB.DB, &bc.sharedDB.WMu, bc.workDir, engine.VectorOptions{})
	bc.embeddingManager.Apply(vectorConfiguration(cfg), emb, vecStore)
	bc.memoryEngine.SetVectorManager(bc.embeddingManager)
	bc.memoryEngine.SetEnabled(cfg.Enabled)
	bc.log.Debug(logger.CatApp, "build: memory engine ready",
		"duration", time.Since(start).String(),
		"has_vector", emb != nil,
	)
}

func (bc *buildContext) createOpenAIEmbedder() embedding.Embedder {
	embModel := bc.cfg.DefaultEmbeddingModel()
	if embModel == nil || !embModel.Enabled {
		bc.log.Debug(logger.CatApp, "build: no enabled embedding model, engine runs without vectors")
		return nil
	}
	embProvider := bc.cfg.EmbeddingProviderByID(embModel.ProviderID)
	if embProvider == nil || !embProvider.Enabled {
		return nil
	}

	apiKey := embProvider.APIKey
	if apiKey == "" {
		apiKey = os.Getenv(embProvider.APIKeyEnv)
	}

	client, err := embedding.NewOpenAI(embedding.OpenAIConfig{
		BaseURL:   embProvider.BaseURL,
		APIKey:    apiKey,
		ModelID:   embModel.ID,
		Dimension: embModel.Dimension,
	})
	if err != nil {
		bc.log.Warn(logger.CatApp, "build: failed to create OpenAI embedder, engine runs without vectors", "err", err)
		return nil
	}
	return client
}
