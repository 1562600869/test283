package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Endpoint struct {
	Name            string            `json:"name"`
	URL             string            `json:"url"`
	Method          string            `json:"method"`
	Headers         map[string]string `json:"headers"`
	Body            string            `json:"body"`
	ExtractRules    map[string]string `json:"extract_rules"`
	WebhookURL    string            `json:"webhook_url"`
}

type Config struct {
	Endpoints []Endpoint `json:"endpoints"`
}

type Snapshot struct {
	Timestamp     string            `json:"timestamp"`
	Version    int               `json:"version"`
	EndpointName string            `json:"endpoint_name"`
	StatusCode int               `json:"status_code"`
	Headers    map[string]string `json:"headers"`
	BodyHash   string            `json:"body_hash"`
	Extracted  map[string]string `json:"extracted"`
	JSONPaths  map[string]bool   `json:"json_paths"`
}

type Change struct {
	Type      string      `json:"type"`
	Severity  string      `json:"severity"`
	Field     string      `json:"field"`
	OldValue  interface{} `json:"old_value"`
	NewValue  interface{} `json:"new_value"`
}

type WebhookPayload struct {
	EndpointName string    `json:"endpoint_name"`
	Timestamp    string    `json:"timestamp"`
	Changes      []Change  `json:"changes"`
	OldSnapshot  *Snapshot `json:"old_snapshot"`
	NewSnapshot  *Snapshot `json:"new_snapshot"`
}

const (
	snapshotDir = "snapshots"
	maxSnapshots = 30
)

func loadConfig(filename string) (*Config, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, err
	}
	return &config, nil
}

func checkEndpoint(endpoint Endpoint) {
	log.Printf("检查端点: %s", endpoint.Name)

	resp, body, err := makeRequest(endpoint)
	if err != nil {
		log.Printf("请求 %s 失败: %v", endpoint.Name, err)
		return
	}
	defer resp.Body.Close()

	headers := make(map[string]string)
	for k, v := range resp.Header {
		headers[k] = strings.Join(v, ", ")
	}

	bodyHash := calculateHash(body)
	extracted := extractFields(body, endpoint.ExtractRules)
	jsonPaths := flattenJSON(body)

	current := &Snapshot{
		Timestamp:     time.Now().Format(time.RFC3339),
		EndpointName: endpoint.Name,
		StatusCode: resp.StatusCode,
		Headers:    headers,
		BodyHash:   bodyHash,
		Extracted:  extracted,
		JSONPaths:  jsonPaths,
	}

	old, err := getLatestSnapshot(endpoint.Name)
	if err != nil {
		log.Printf("获取最新快照失败: %v", err)
		if err := saveSnapshot(current); err != nil {
			log.Printf("保存快照失败: %v", err)
		}
		return
	}

	changes := compareSnapshots(old, current)
	if len(changes) > 0 {
		log.Printf("检测到 %s 的变更: %d 处", endpoint.Name, len(changes))
		for _, c := range changes {
			log.Printf("  [%s] %s: %v -> %v", c.Severity, c.Type, c.OldValue, c.NewValue)
		}

		current.Version = old.Version + 1
		if err := saveSnapshot(current); err != nil {
			log.Printf("保存快照失败: %v", err)
		}

		if endpoint.WebhookURL != "" {
			go func() {
				if err := sendWebhook(endpoint.WebhookURL, endpoint.Name, old, current, changes); err != nil {
					log.Printf("发送webhook失败: %v", err)
				}
			}()
		}
	} else {
		log.Printf("端点 %s 无变更", endpoint.Name)
	}
}

func makeRequest(endpoint Endpoint) (*http.Response, []byte, error) {
	method := endpoint.Method
	if method == "" {
		method = "GET"
	}

	var bodyReader io.Reader
	if endpoint.Body != "" {
		bodyReader = strings.NewReader(endpoint.Body)
	}

	req, err := http.NewRequest(method, endpoint.URL, bodyReader)
	if err != nil {
		return nil, nil, err
	}

	for k, v := range endpoint.Headers {
		req.Header.Set(k, v)
	}

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		resp.Body.Close()
		return nil, nil, err
	}

	return resp, body, nil
}

func calculateHash(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func extractFields(body []byte, rules map[string]string) map[string]string {
	result := make(map[string]string)
	if len(rules) == 0 {
		return result
	}

	var data map[string]interface{}
	if err := json.Unmarshal(body, &data); err != nil {
		return result
	}

	for key, path := range rules {
		if value := extractByPath(data, path); value != "" {
			result[key] = value
		}
	}
	return result
}

func extractByPath(data map[string]interface{}, path string) string {
	parts := strings.Split(path, ".")
	current := data
	for i, part := range parts {
		if i == len(parts)-1 {
			if val, ok := current[part]; ok {
				return fmt.Sprintf("%v", val)
			}
			return ""
		}
		if next, ok := current[part].(map[string]interface{}); ok {
			current = next
		} else {
			return ""
		}
	}
	return ""
}

func flattenJSON(body []byte) map[string]bool {
	result := make(map[string]bool)
	var data interface{}
	if err := json.Unmarshal(body, &data); err != nil {
		return result
	}
	flattenValue(data, "", result)
	return result
}

func flattenValue(data interface{}, prefix string, result map[string]bool) {
	switch v := data.(type) {
	case map[string]interface{}:
		for k, val := range v {
			fullKey := k
			if prefix != "" {
				fullKey = prefix + "." + k
			}
			result[fullKey] = true
			flattenValue(val, fullKey, result)
		}
	case []interface{}:
		for i, item := range v {
			fullKey := fmt.Sprintf("%s[%d]", prefix, i)
			flattenValue(item, fullKey, result)
		}
	}
}

func getSnapshotDir(endpointName string) string {
	return filepath.Join(snapshotDir, endpointName)
}

func getLatestSnapshot(endpointName string) (*Snapshot, error) {
	dir := getSnapshotDir(endpointName)
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no snapshots found")
	}

	sort.Sort(sort.Reverse(sort.StringSlice(files)))

	var latest Snapshot
	data, err := os.ReadFile(files[0])
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &latest); err != nil {
		return nil, err
	}
	return &latest, nil
}

func saveSnapshot(snap *Snapshot) error {
	dir := getSnapshotDir(snap.EndpointName)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	if snap.Version == 0 {
		snap.Version = 1
	}

	timestamp := time.Now().Format("20060102_150405")
	filename := filepath.Join(dir, fmt.Sprintf("%s_v%d_%s.json", snap.EndpointName, snap.Version, timestamp))

	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}

	if err := os.WriteFile(filename, data, 0644); err != nil {
		return err
	}

	return cleanupOldSnapshots(snap.EndpointName)
}

func cleanupOldSnapshots(endpointName string) error {
	dir := getSnapshotDir(endpointName)
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return err
	}

	if len(files) <= maxSnapshots {
		return nil
	}

	sort.Strings(files)
	oldestFile := files[0]
	if err := os.Remove(oldestFile); err != nil {
		log.Printf("删除旧快照失败: %s, %v", oldestFile, err)
		return err
	}
	log.Printf("已删除最旧快照: %s", oldestFile)
	return nil
}

func compareSnapshots(old, new *Snapshot) []Change {
	var changes []Change

	if old.StatusCode != new.StatusCode {
		changes = append(changes, Change{
			Type:     "status_code",
			Severity: "Breaking",
			Field:    "status_code",
			OldValue:  old.StatusCode,
			NewValue:  new.StatusCode,
		})
	}

	headerChanges := compareHeaders(old.Headers, new.Headers)
	changes = append(changes, headerChanges...)

	fieldChanges := compareJSONPaths(old.JSONPaths, new.JSONPaths)
	changes = append(changes, fieldChanges...)

	extractedChanges := compareExtracted(old.Extracted, new.Extracted)
	changes = append(changes, extractedChanges...)

	return changes
}

func compareHeaders(old, new map[string]string) []Change {
	var changes []Change

	for k, oldVal := range old {
		if newVal, ok := new[k]; !ok {
			changes = append(changes, Change{
				Type:     "header_removed",
				Severity: "Breaking",
				Field:    k,
				OldValue:  oldVal,
				NewValue:  nil,
			})
		} else if oldVal != newVal {
			changes = append(changes, Change{
				Type:     "header_changed",
				Severity: "Non-Breaking",
				Field:    k,
				OldValue:  oldVal,
				NewValue:  newVal,
			})
		}
	}

	for k, newVal := range new {
		if _, ok := old[k]; !ok {
			changes = append(changes, Change{
				Type:     "header_added",
				Severity: "Non-Breaking",
				Field:    k,
				OldValue:  nil,
				NewValue:  newVal,
			})
		}
	}

	return changes
}

func compareJSONPaths(old, new map[string]bool) []Change {
	var changes []Change

	for path := range old {
		if !new[path] {
			changes = append(changes, Change{
				Type:     "path_removed",
				Severity: "Breaking",
				Field:    path,
				OldValue:  true,
				NewValue:  false,
			})
		}
	}

	for path := range new {
		if !old[path] {
			changes = append(changes, Change{
				Type:     "path_added",
				Severity: "Non-Breaking",
				Field:    path,
				OldValue:  false,
				NewValue:  true,
			})
		}
	}

	return changes
}

func compareExtracted(old, new map[string]string) []Change {
	var changes []Change

	for k, oldVal := range old {
		if newVal, ok := new[k]; !ok {
			changes = append(changes, Change{
				Type:     "extracted_removed",
				Severity: "Breaking",
				Field:    k,
				OldValue:  oldVal,
				NewValue:  nil,
			})
		} else if oldVal != newVal {
			changes = append(changes, Change{
				Type:     "extracted_changed",
				Severity: "Non-Breaking",
				Field:    k,
				OldValue:  oldVal,
				NewValue:  newVal,
			})
		}
	}

	for k, newVal := range new {
		if _, ok := old[k]; !ok {
			changes = append(changes, Change{
				Type:     "extracted_added",
				Severity: "Non-Breaking",
				Field:    k,
				OldValue:  nil,
				NewValue:  newVal,
			})
		}
	}

	return changes
}

func sendWebhook(url, endpointName string, old, new *Snapshot, changes []Change) error {
	payload := WebhookPayload{
		EndpointName: endpointName,
		Timestamp:    time.Now().Format(time.RFC3339),
		Changes:      changes,
		OldSnapshot:  old,
		NewSnapshot:  new,
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	resp, err := http.Post(url, "application/json", strings.NewReader(string(data)))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	log.Printf("Webhook发送成功，状态码: %d", resp.StatusCode)
	return nil
}

func main() {
	configFile := flag.String("config", "endpoints.json", "配置文件路径")
	intervalStr := flag.String("interval", "5m", "轮询间隔 (例如 5m, 1h, 30s")
	flag.Parse()

	interval, err := time.ParseDuration(*intervalStr)
	if err != nil {
		log.Fatalf("无效的间隔时间: %v", err)
	}

	config, err := loadConfig(*configFile)
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	if err := os.MkdirAll(snapshotDir, 0755); err != nil {
		log.Fatalf("创建快照目录失败: %v", err)
	}

	log.Printf("API变更检测启动，配置文件: %s, 间隔: %v", *configFile, interval)

	for {
		for _, endpoint := range config.Endpoints {
			go checkEndpoint(endpoint)
		}
		time.Sleep(interval)
	}
}
