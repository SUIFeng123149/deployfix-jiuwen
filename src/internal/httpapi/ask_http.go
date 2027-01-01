package httpapi

import (
	"net/http"

	"deployfix/src/internal/pyjson"
)

// ask `POST /api/ask`。
func (s *Server) ask(w http.ResponseWriter, r *http.Request) {
	body, ok := decodeBodyObject(w, r)
	if !ok {
		return
	}
	if _, ok := validateStringField(w, body, "text", true, ""); !ok {
		return
	}
	for _, field := range []string{"project", "template", "deploy_dir", "deploy_mode"} {
		if !validateOptionalStringField(w, body, field) {
			return
		}
	}
	if value, present := body.Get("params"); present {
		if _, ok := value.(*pyjson.Object); !ok {
			writeJSON(w, http.StatusUnprocessableEntity,
				fastapiField(value, "params", "dict_type", "Input should be a valid dictionary"))
			return
		}
	}
	payload, err := s.deps.Ask(body)
	if err != nil {
		respondError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSONOrdered(w, http.StatusOK, payload)
}

func validateOptionalStringField(w http.ResponseWriter, body *pyjson.Object, field string) bool {
	value, present := body.Get(field)
	if !present || value == nil {
		return true
	}
	if _, ok := value.(string); !ok {
		writeJSON(w, http.StatusUnprocessableEntity,
			fastapiField(value, field, "string_type", "Input should be a valid string"))
		return false
	}
	return true
}
