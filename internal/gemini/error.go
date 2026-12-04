package gemini

import (
	"encoding/json"
	"net/http"
)

type ErrorBody struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

type APIError struct {
	Error ErrorBody `json:"error"`
}

// HTTPStatusToGeminiStatus maps HTTP status codes to Google RPC status strings.
func HTTPStatusToGeminiStatus(code int) string {
	switch code {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusPaymentRequired, http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case 499:
		return "CANCELLED"
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return "UNAVAILABLE"
	case http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
	default:
		return "INTERNAL"
	}
}

// WriteError writes a standard Gemini JSON error response.
func WriteError(w http.ResponseWriter, code int, status, message string) {
	if status == "" {
		status = HTTPStatusToGeminiStatus(code)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(APIError{
		Error: ErrorBody{
			Code:    code,
			Message: message,
			Status:  status,
		},
	})
}
