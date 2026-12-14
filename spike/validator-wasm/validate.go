package main

import (
	"encoding/json"
	"strings"

	backup "github.com/aerospike/aerospike-backup-service/v3"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/dto/decoder"
	"github.com/aerospike/aerospike-backup-service/v3/pkg/validation"
)

type request struct {
	ABI       int               `json:"abi"`
	Kind      string            `json:"kind"`
	Documents map[string]string `json:"documents"`
	Strict    bool              `json:"strict"`
}

type issue struct {
	Message string `json:"message"`
}

type response struct {
	ABI        int     `json:"abi"`
	ABSVersion string  `json:"absVersion"`
	OK         bool    `json:"ok"`
	Issues     []issue `json:"issues,omitempty"`
}

func validateRequestJSON(data []byte) []byte {
	absVersion := strings.TrimSpace(backup.Version)
	out := func(resp response) []byte {
		b, err := json.Marshal(resp)
		if err != nil {
			return []byte(`{"abi":1,"ok":false,"issues":[{"message":"marshal failed"}]}`)
		}
		return append(b, '\n')
	}

	var req request
	if err := json.Unmarshal(data, &req); err != nil {
		return out(response{ABI: 1, ABSVersion: absVersion, OK: false, Issues: []issue{{Message: err.Error()}}})
	}

	if req.ABI != 1 {
		return out(response{ABI: 1, ABSVersion: absVersion, OK: false, Issues: []issue{{Message: "unsupported abi"}}})
	}

	if req.Kind != "full-config" {
		return out(response{
			ABI: 1, ABSVersion: absVersion, OK: false,
			Issues: []issue{{Message: "unsupported kind: " + req.Kind}},
		})
	}

	doc, ok := req.Documents["config"]
	if !ok {
		for _, v := range req.Documents {
			doc = v
			ok = true
			break
		}
	}
	if !ok || doc == "" {
		return out(response{ABI: 1, ABSVersion: absVersion, OK: false, Issues: []issue{{Message: "missing config document"}}})
	}

	var cfg dto.Config
	if err := decoder.Deserialize(&cfg, strings.NewReader(doc), decoder.YAML); err != nil {
		return out(response{ABI: 1, ABSVersion: absVersion, OK: false, Issues: []issue{{Message: err.Error()}}})
	}

	if err := validation.ValidateConfiguration(&cfg); err != nil {
		return out(response{ABI: 1, ABSVersion: absVersion, OK: false, Issues: []issue{{Message: err.Error()}}})
	}

	return out(response{ABI: 1, ABSVersion: absVersion, OK: true})
}
