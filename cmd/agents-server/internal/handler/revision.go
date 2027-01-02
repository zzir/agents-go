package handler

import (
	"math"

	"github.com/gin-gonic/gin"

	"github.com/zzir/agents-go/cmd/agents-server/internal/store"
)

// Call after the visibility and edit gates and before any external effects.
// The store repeats this comparison under the write lock.
func requireReview(c *gin.Context, id string, version int64, set string) error {
	review, err := parseReview(c, set != "")
	if err != nil {
		return err
	}
	if err := review.Check(id, version, set); err != nil {
		return err
	}
	c.Request = c.Request.WithContext(store.WithReview(c.Request.Context(), review))
	return nil
}

func reviewScoped(c *gin.Context, row any, deleting bool) error {
	switch r := row.(type) {
	case *store.Provider:
		return requireReview(c, r.ID, r.EditVersion, "")
	case *store.McpServerConfig:
		return requireReview(c, r.ID, r.EditVersion, "")
	case *store.Skill:
		return requireReview(c, r.ID, r.EditVersion, "")
	case *store.AgentConfig:
		set := ""
		if deleting {
			set = r.SetRevision
		}
		return requireReview(c, r.ID, r.EditVersion, set)
	case *store.Workflow:
		set := ""
		if deleting {
			set = r.SetRevision
		}
		return requireReview(c, r.ID, r.EditVersion, set)
	}
	return store.ErrInvalidRevision
}

func rejectCreateReview(c *gin.Context) error {
	h := c.Request.Header
	if hasRevisionQuery(c) || len(h.Values("Expected-Revision")) != 0 || len(h.Values("Expected-Set-Revision")) != 0 {
		return badRequest("Creation does not accept an existing revision.")
	}
	return nil
}

func parseReview(c *gin.Context, cascade bool) (store.Review, error) {
	h := c.Request.Header
	target, err := store.ParseRevision(h.Values("Expected-Revision"))
	if err != nil {
		return store.Review{}, badRequest("Expected-Revision must contain one revision.")
	}
	review := store.Review{Target: target}
	values := h.Values("Expected-Set-Revision")
	if cascade {
		if len(values) != 1 || !store.IsID(values[0]) || values[0] == "00000000-0000-0000-0000-000000000000" {
			return store.Review{}, badRequest("Expected-Set-Revision must contain one set revision.")
		}
		review.Set = values[0]
	} else if len(values) > 0 {
		return store.Review{}, badRequest("Unexpected set revision.")
	}
	if hasRevisionQuery(c) {
		return store.Review{}, badRequest("Use Expected-Revision.")
	}
	return review, nil
}

func hasRevisionQuery(c *gin.Context) bool {
	q := c.Request.URL.Query()
	for _, key := range []string{"revision", "version", "updated_at", "expected_revision", "expected_set_revision", "set_revision"} {
		if q.Has(key) {
			return true
		}
	}
	return false
}

func commandVersion(c *gin.Context, id string) (int, error) {
	review, err := parseReview(c, false)
	if err != nil {
		return 0, err
	}
	if review.Target.ID != id {
		return 0, store.ErrRevisionConflict
	}
	return imVersion(review.Target.Counter)
}

// IM stores versions as int. Truncation could make a stale token match a live row.
func imVersion(counter int64) (int, error) {
	if counter < 1 || counter > math.MaxInt {
		return 0, badRequest("IM revision counter is out of range.")
	}
	return int(counter), nil
}
