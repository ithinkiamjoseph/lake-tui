package main

import (
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
)

type metadata map[string]json.RawMessage

func metadataValue[T any](m metadata, key string) T {
	var value T
	_ = json.Unmarshal(m[key], &value)
	return value
}

func metadataWith[T any](m metadata, key string, value T) metadata {
	updated := make(metadata, len(m)+1)
	maps.Copy(updated, m)
	updated[key], _ = json.Marshal(value)
	return updated
}

// Check the row version before replacing the merged metadata object.
func updateMetadata[T any](c *client, table, id, key string, value T) error {
	return mergeMetadata(c, table, id, map[string]any{key: value})
}

// mergeMetadata sets several metadata keys at once, keeping the others.
func mergeMetadata(c *client, table, id string, values map[string]any) error {
	query := url.Values{"id": {"eq." + id}, "deleted_at": {"is.null"}, "select": {"metadata,updated_at"}}
	for range 3 {
		var rows []struct {
			Metadata  metadata `json:"metadata"`
			UpdatedAt string   `json:"updated_at"`
		}
		if _, err := c.rest(http.MethodGet, table, query, "", nil, &rows); err != nil {
			return err
		}
		if len(rows) == 0 {
			return errors.New("row no longer exists")
		}
		current := rows[0]
		version := "is.null"
		if current.UpdatedAt != "" {
			version = "eq." + current.UpdatedAt
		}
		patch := url.Values{
			"id": query["id"], "deleted_at": query["deleted_at"],
			"select": {"id"}, "updated_at": {version},
		}
		var updated []struct{ ID string }
		merged := current.Metadata
		for key, value := range values {
			merged = metadataWith(merged, key, value)
		}
		body := map[string]any{"metadata": merged}
		if _, err := c.rest(http.MethodPatch, table, patch, "return=representation", body, &updated); err != nil {
			return err
		}
		if len(updated) > 0 {
			return nil
		}
	}
	return errors.New("metadata changed while saving; try again")
}
