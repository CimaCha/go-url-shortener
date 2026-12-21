package model

// InternalStats counts stored short URLs and distinct owners.
type InternalStats struct {
	Users int `json:"users"`
	URLs  int `json:"urls"`
}
