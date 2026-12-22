package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/apresai/2ndbrain/internal/ai"
	"github.com/apresai/2ndbrain/internal/llama"
	"github.com/apresai/2ndbrain/internal/output"
	"github.com/spf13/cobra"
)

type localModelReadiness struct {
	ID         string `json:"id"`
	Role       string `json:"role"`
	Downloaded bool   `json:"downloaded"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
	Running    bool   `json:"running"`
	Healthy    bool   `json:"healthy"`
	Endpoint   string `json:"endpoint,omitempty"`
}

type localReadinessReport struct {
	EnginePath    string                `json:"engine_path"`
	EngineReady   bool                  `json:"engine_ready"`
	MetalSupport  bool                  `json:"metal_support"`
	AgentLoaded   bool                  `json:"agent_loaded"`
	Models        []localModelReadiness `json:"models"`
	Embeddings    *localEmbeddingCount  `json:"embeddings,omitempty"`
	Overall       string                `json:"overall"`
	Actions       []string              `json:"actions,omitempty"`
}

type localEmbeddingCount struct {
	Indexed      int `json:"indexed"`
	Total        int `json:"total"`
	NeedIndexing int `json:"need_indexing"`
}

var aiLocalCmd = &cobra.Command{
	Use:   "local",
	Short: "Check local AI readiness",
	Long:  "Checks the bundled llama.cpp Metal engine, downloaded Gemma GGUF models, and vault embedding status.",
	RunE:  runAILocal,
}

func init() {
	aiCmd.AddCommand(aiLocalCmd)
}

func runAILocal(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	var embStats *localEmbeddingCount
	cfg := ai.DefaultAIConfig()
	v, err := openVault()
	if err == nil {
		defer v.Close()
		cfg = v.Config.AI
		embedCount, _ := v.DB.EmbeddingCount()
		var docCount int
		v.DB.Conn().QueryRow("SELECT COUNT(*) FROM documents").Scan(&docCount)
		stale, _ := v.DB.DocumentsNeedingEmbedding(cfg.EmbeddingModel)
		embStats = &localEmbeddingCount{
			Indexed:      embedCount,
			Total:        docCount,
			NeedIndexing: len(stale),
		}
	}

	es := llama.Status(ctx)
	roleByName := make(map[llama.Role]llama.RoleStatus, len(es.Roles))
	for _, rs := range es.Roles {
		roleByName[rs.Role] = rs
	}

	embedModel := llama.DefaultEmbedModelID
	if cfg.EffectiveEmbeddingProvider() == "llama-local" && cfg.EmbeddingModel != "" {
		embedModel = cfg.EmbeddingModel
	}
	genModel := "gemma4-e2b"
	if cfg.EffectiveGenerationProvider() == "llama-local" && cfg.GenerationModel != "" {
		genModel = cfg.GenerationModel
	}
	rerankModel := ai.DefaultRerankModel
	if cfg.EffectiveRerankProvider() == "llama-local" && cfg.Rerank.Model != "" {
		rerankModel = cfg.Rerank.Model
	}

	specs := []struct {
		id   string
		role llama.Role
	}{
		{embedModel, llama.RoleEmbed},
		{genModel, llama.RoleGen},
		{rerankModel, llama.RoleRerank},
	}
	models := make([]localModelReadiness, 0, len(specs))
	var actions []string
	for _, s := range specs {
		ms := llama.ModelStatus(s.id)
		rs := roleByName[s.role]
		entry := localModelReadiness{
			ID:         s.id,
			Role:       string(s.role),
			Downloaded: ms.Present,
			SizeBytes:  ms.SizeBytes,
			Running:    rs.Port > 0,
			Healthy:    rs.Healthy,
		}
		if rs.Port > 0 {
			entry.Endpoint = fmt.Sprintf("http://127.0.0.1:%d", rs.Port)
		}
		models = append(models, entry)
		if !ms.Present && s.role != llama.RoleRerank {
			actions = append(actions, fmt.Sprintf("run `2nb ai engine pull %s`", s.id))
		}
	}

	metal := llama.HostSupportsMetal()
	engineReady := es.EnginePath != ""
	if !engineReady {
		actions = append([]string{"install the bundled SecondBrain app or place llama-server on PATH"}, actions...)
	}
	overall := "ready"
	if !engineReady || !models[0].Downloaded {
		overall = "action_needed"
	}

	report := &localReadinessReport{
		EnginePath:   es.EnginePath,
		EngineReady:  engineReady,
		MetalSupport: metal,
		AgentLoaded:  es.AgentLoaded,
		Models:       models,
		Embeddings:   embStats,
		Overall:      overall,
		Actions:      actions,
	}

	format := getFormat(cmd)
	if format != "" {
		return output.Write(os.Stdout, format, report)
	}

	renderLocalReport(report)
	return nil
}

func renderLocalReport(r *localReadinessReport) {
	fmt.Println("Local AI Readiness (llama-local)")
	fmt.Println("================================")
	if r.EngineReady {
		fmt.Printf("Engine:            ready (%s)\n", r.EnginePath)
	} else {
		fmt.Println("Engine:            not found")
	}
	if r.MetalSupport {
		fmt.Println("Metal GPU:         supported")
	} else {
		fmt.Println("Metal GPU:         not available")
	}
	if r.AgentLoaded {
		fmt.Println("Supervisor agent:  loaded")
	}
	fmt.Println()

	for _, m := range r.Models {
		status := "not downloaded"
		if m.Downloaded {
			status = fmt.Sprintf("downloaded (%d MB)", m.SizeBytes/(1024*1024))
		}
		if m.Healthy {
			status += ", running"
		}
		fmt.Printf("%-18s %s (%s)\n", m.Role+":", m.ID, status)
	}
	fmt.Println()

	if r.Embeddings != nil {
		fmt.Printf("Embeddings:        %d/%d documents", r.Embeddings.Indexed, r.Embeddings.Total)
		if r.Embeddings.NeedIndexing > 0 {
			fmt.Printf(" (%d need indexing)", r.Embeddings.NeedIndexing)
		}
		fmt.Println()
		fmt.Println()
	}

	if r.Overall == "ready" {
		fmt.Println("Overall:           Ready")
	} else {
		fmt.Println("Overall:           Action needed")
		for _, a := range r.Actions {
			fmt.Printf("  -> %s\n", a)
		}
	}
}
