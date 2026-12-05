package busyrefusal

import "net/http"

type Marker interface {
	MarkRefusedAsBusy()
}

func Mark(response http.ResponseWriter) {
	for depth := 0; response != nil && depth < 16; depth++ {
		if marker, ok := response.(Marker); ok {
			marker.MarkRefusedAsBusy()
			return
		}
		wrapped, ok := response.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return
		}
		response = wrapped.Unwrap()
	}
}
