package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
)

const (
	activity26CreationDataLimit = 1 << 20
	activity26VideoModel        = "wan3.0-video"
)

func (api *CaiyunAPI) activity26CreationUser(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if api == nil || api.client == nil {
		return "", errors.New("AI创作客户端不可用，未发送请求")
	}
	userID := strings.TrimSpace(api.client.GetUserDomainID())
	if userID == "" || len(userID) > 256 || strings.ContainsAny(userID, "\r\n\x00") {
		return "", errors.New("AI创作缺少有效用户标识，未发送请求")
	}
	return userID, nil
}

// Bound structural work as well as bytes, and reject duplicate object keys so
// conflicting entitlement/resource fields cannot silently overwrite each other.
func activity26CreationJSON(data []byte) (any, bool) {
	if len(data) == 0 || len(data) > activity26CreationDataLimit {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	remaining := 4096
	var read func(int) (any, bool)
	read = func(depth int) (any, bool) {
		remaining--
		if depth > 12 || remaining < 0 {
			return nil, false
		}
		token, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		delimiter, composite := token.(json.Delim)
		if !composite {
			return token, true
		}
		switch delimiter {
		case '{':
			object := make(map[string]any)
			for decoder.More() {
				keyToken, err := decoder.Token()
				key, ok := keyToken.(string)
				if err != nil || !ok || len(object) >= 128 {
					return nil, false
				}
				if _, duplicate := object[key]; duplicate {
					return nil, false
				}
				value, ok := read(depth + 1)
				if !ok {
					return nil, false
				}
				object[key] = value
			}
			end, err := decoder.Token()
			return object, err == nil && end == json.Delim('}')
		case '[':
			array := make([]any, 0)
			for decoder.More() {
				if len(array) >= 128 {
					return nil, false
				}
				value, ok := read(depth + 1)
				if !ok {
					return nil, false
				}
				array = append(array, value)
			}
			end, err := decoder.Token()
			return array, err == nil && end == json.Delim(']')
		default:
			return nil, false
		}
	}
	root, ok := read(0)
	if !ok {
		return nil, false
	}
	_, err := decoder.Token()
	return root, err == io.EOF
}

// Only documented field names are interpreted. Nested JSON strings are useful
// for advert metadata, but never reinterpret the selected sendMsg itself.
func activity26CreationValues(root any, field string, mclawOnly bool) ([]any, bool) {
	var values []any
	remaining := 4096
	var walk func(any, int) bool
	walk = func(value any, depth int) bool {
		remaining--
		if depth > 12 || remaining < 0 {
			return false
		}
		switch node := value.(type) {
		case map[string]any:
			if mclawOnly {
				if kind, exists := node["agentType"]; exists {
					name, valid := kind.(string)
					if !valid {
						return false
					}
					if name != "mclaw" {
						return true
					}
				}
			}
			for key, child := range node {
				if key == field {
					values = append(values, child)
					if len(values) > 128 {
						return false
					}
					continue
				}
				if !walk(child, depth+1) {
					return false
				}
			}
		case []any:
			for _, child := range node {
				if !walk(child, depth+1) {
					return false
				}
			}
		case string:
			if field == "sendMsg" && strings.HasPrefix(strings.TrimSpace(node), "{") {
				if decoded, valid := activity26CreationJSON([]byte(node)); valid {
					return walk(decoded, depth+1)
				}
			}
		}
		return true
	}
	valid := walk(root, 0)
	return values, valid
}

func activity26CreationInteger(value any) (int64, bool) {
	var text string
	switch number := value.(type) {
	case json.Number:
		text = number.String()
	case string:
		text = number
	default:
		return 0, false
	}
	if text == "" {
		return 0, false
	}
	for _, character := range text {
		if character < '0' || character > '9' {
			return 0, false
		}
	}
	number, err := strconv.ParseInt(text, 10, 64)
	return number, err == nil
}

func activity26CreationID(value any) (string, bool) {
	var text string
	switch id := value.(type) {
	case string:
		text = id
	case json.Number:
		if number, valid := activity26CreationInteger(id); !valid || number <= 0 {
			return "", false
		}
		text = id.String()
	default:
		return "", false
	}
	if text == "" || text == "0" || len(text) > 128 {
		return "", false
	}
	for _, character := range text {
		if !(character >= '0' && character <= '9') && !(character >= 'a' && character <= 'z') && !(character >= 'A' && character <= 'Z') && character != '_' && character != '-' {
			return "", false
		}
	}
	if strings.HasPrefix(text, "-") {
		return "", false
	}
	return text, true
}

func activity26CreationUniqueID(root any) (any, bool) {
	values, valid := activity26CreationValues(root, "openclawId", true)
	if !valid {
		return nil, false
	}
	var selected any
	var selectedKey string
	for _, value := range values {
		switch id := value.(type) {
		case nil:
			continue
		case string:
			if id == "" || id == "0" {
				continue
			}
		case json.Number:
			if id == "0" {
				continue
			}
		}
		key, valid := activity26CreationID(value)
		if !valid || (selectedKey != "" && selectedKey != key) {
			return nil, false
		}
		if selected == nil {
			selected, selectedKey = value, key
		}
	}
	return selected, true
}

func activity26VideoFailure(err error) (*Activity26ActionResult, error) {
	var business *ActivityBusinessError
	if errors.As(err, &business) && business.Code == "10000007" {
		return &Activity26ActionResult{Message: "视频可用额度不足，未购买额度、未更换模型或重提"}, nil
	}
	return nil, err
}

// The only generation configuration used here is source-confirmed in
// probe_videocreate4.py:12-15. config/get comes from probe_videocreate.py:12-14;
// estimate uses the identical payload (probe_10021_cheap.py:14-16). Never send a
// create merely to probe models or substitute another model after rejection.
func (api *CaiyunAPI) Activity26CreateVideoContext(ctx context.Context) (*Activity26ActionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	userID, err := api.activity26CreationUser(ctx)
	if err != nil {
		return nil, err
	}
	body, err := api.activity26AIRawContext(ctx, "POST", "/api/videosec/videocreation/config/get", map[string]string{
		"channelId": "100101", "userId": userID,
	}, false)
	if err != nil {
		return nil, err
	}
	data, err := activity26AIData("视频创作配置", body)
	if err != nil {
		return nil, err
	}
	configuration, valid := activity26CreationJSON(data)
	if !valid {
		return &Activity26ActionResult{Message: "视频创作配置字段不明，未创建视频"}, nil
	}
	models, valid := activity26CreationValues(configuration, "modelCode", false)
	available := false
	for _, model := range models {
		if code, ok := model.(string); ok && code == activity26VideoModel {
			available = true
		}
	}
	if !valid || !available {
		return &Activity26ActionResult{Message: "视频配置未明确提供已确认模型，未创建或更换模型"}, nil
	}
	payload := map[string]any{
		"channelId": "100101", "userId": userID, "generateMode": 2, "modelCode": activity26VideoModel,
		"prompt":        "清晨，一座原创的几何玻璃温室漂浮在宁静湖面，轻雾缓缓散开，镜头平稳前移。仅生成原创画面，无声、无音轨、无配乐、无音效，不出现影视角色、商标或既有作品。",
		"imageFileList": nil, "ratio": "16:9", "duration": 5, "quality": "720P",
	}
	body, err = api.activity26AIRawContext(ctx, "POST", "/api/videosec/videocreation/task/estimate", payload, false)
	if err != nil {
		return activity26VideoFailure(err)
	}
	data, err = activity26AIData("视频创作估价", body)
	if err != nil {
		return activity26VideoFailure(err)
	}
	estimate, valid := activity26CreationJSON(data)
	estimateObject, object := estimate.(map[string]any)
	tokens, priceKnown := activity26CreationInteger(estimateObject["estimatedTokens"])
	if !valid || !object || !priceKnown || tokens <= 0 {
		return &Activity26ActionResult{Message: "视频创作计价字段未确认，未创建视频"}, nil
	}
	// The documented API exposes sufficient/userBalance on create, not estimate
	// (probe_video_balance.py:15). Let its native balance check reject the single
	// authorized paid operation; do not invent an allowance or buy more tokens.
	body, err = api.activity26AIRawContext(ctx, "POST", "/api/videosec/videocreation/task/create", payload, false)
	if err != nil {
		return activity26VideoFailure(err)
	}
	data, err = activity26AIData("视频创作", body)
	if err != nil {
		var business *ActivityBusinessError
		if errors.As(err, &business) {
			return activity26VideoFailure(err)
		}
		return nil, ErrActivity26OutcomeUnknown
	}
	created, valid := activity26CreationJSON(data)
	createdObject, object := created.(map[string]any)
	if !valid || !object {
		return nil, ErrActivity26OutcomeUnknown
	}
	sufficient, known := createdObject["sufficient"].(bool)
	if !known {
		return nil, ErrActivity26OutcomeUnknown
	}
	if !sufficient {
		return &Activity26ActionResult{Message: "视频服务端确认额度不足，未购买额度、未更换模型或重提"}, nil
	}
	if _, valid := activity26CreationID(createdObject["taskId"]); !valid {
		return nil, ErrActivity26OutcomeUnknown
	}
	if balance, present := createdObject["userBalance"]; present {
		if _, valid := activity26CreationInteger(balance); !valid {
			return nil, ErrActivity26OutcomeUnknown
		}
	}
	if ctx.Err() != nil {
		return nil, errors.Join(ErrActivity26OutcomeUnknown, ctx.Err())
	}
	return &Activity26ActionResult{Performed: true, Message: "视频创作已受理，等待活动任务表确认；未购买额外额度"}, nil
}

func activity26MClawRight(root any) (int64, bool) {
	values, valid := activity26CreationValues(root, "rightStatus", false)
	if !valid || len(values) == 0 {
		return 0, false
	}
	var selected int64
	for index, value := range values {
		status, known := activity26CreationInteger(value)
		if !known || status > 1 || (index > 0 && selected != status) {
			return 0, false
		}
		selected = status
	}
	return selected, true
}

func activity26MClawUnavailable(root any) (bool, bool) {
	values, valid := activity26CreationValues(root, "status", true)
	if !valid {
		return false, false
	}
	unavailable := false
	for _, value := range values {
		status, known := activity26CreationInteger(value)
		if !known {
			return false, false
		}
		unavailable = unavailable || status == 3
	}
	return unavailable, true
}

func activity26MClawPrompt(data json.RawMessage) (string, bool) {
	advert, valid := activity26CreationJSON(data)
	if !valid {
		return "", false
	}
	values, valid := activity26CreationValues(advert, "sendMsg", false)
	if !valid || len(values) == 0 {
		return "", false
	}
	var prompt string
	for _, value := range values {
		text, known := value.(string)
		if !known || strings.TrimSpace(text) == "" || len(text) > 8192 || strings.ContainsRune(text, '\x00') || (prompt != "" && prompt != text) {
			return "", false
		}
		prompt = text
	}
	return prompt, strings.Contains(prompt, "图书馆") && (strings.Contains(prompt, "页面") || strings.Contains(prompt, "网页"))
}

// Only an explicit empty agent list permits creation. Unknown response shapes
// or conflicting runtime IDs are pending, never a reason to create duplicates.
// Creation constants come from probe_agent_create2.py:12-16; no purchased
// entitlement or alternate provider is used.
func (api *CaiyunAPI) Activity26MClawContext(ctx context.Context) (*Activity26ActionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	userID, err := api.activity26CreationUser(ctx)
	if err != nil {
		return nil, err
	}
	body, err := api.activity26AIRawContext(ctx, "POST", "/api/openclaw/list", map[string]string{
		"sourceChannel": "101", "userId": userID,
	}, false)
	if err != nil {
		return nil, err
	}
	data, err := activity26AIData("MClaw权益查询", body)
	if err != nil {
		return nil, err
	}
	entitlement, valid := activity26CreationJSON(data)
	right, known := activity26MClawRight(entitlement)
	if !valid || !known {
		return &Activity26ActionResult{Message: "MClaw权益字段未确认，未创建代理或对话"}, nil
	}
	if right == 0 {
		return &Activity26ActionResult{Message: "MClaw当前没有可用权益，未购买权益、未创建代理或对话"}, nil
	}
	body, err = api.activity26AIRawContext(ctx, "POST", "/api/adapter/assistant/agent/list", map[string]string{}, false)
	if err != nil {
		return nil, err
	}
	data, err = activity26AIData("MClaw已有代理查询", body)
	if err != nil {
		return nil, err
	}
	agents, valid := activity26CreationJSON(data)
	if !valid || agents == nil {
		return &Activity26ActionResult{Message: "MClaw已有代理列表字段不明，未创建代理或对话"}, nil
	}
	openclawID, unique := activity26CreationUniqueID([]any{entitlement, agents})
	if !unique {
		return &Activity26ActionResult{Message: "MClaw已有代理标识不明或冲突，未创建代理或对话"}, nil
	}
	if unavailable, known := activity26MClawUnavailable(agents); !known {
		return &Activity26ActionResult{Message: "MClaw已有代理状态字段不明，未创建代理或对话"}, nil
	} else if unavailable {
		return &Activity26ActionResult{Message: "MClaw已有代理状态不可用，未重复创建或改用其他服务"}, nil
	}
	if openclawID == nil {
		list, explicitList := agents.([]any)
		if !explicitList || len(list) != 0 {
			return &Activity26ActionResult{Message: "MClaw已有代理复用字段未确认，未重复创建"}, nil
		}
	}
	advert, err := api.activity26AdTemplatesContext(ctx, "49589")
	if err != nil {
		return nil, err
	}
	prompt, valid := activity26MClawPrompt(advert)
	if !valid {
		return &Activity26ActionResult{Message: "MClaw图书馆页面广告提示字段未确认，未创建代理或对话"}, nil
	}
	if openclawID == nil {
		body, err = api.activity26AIRawContext(ctx, "POST", "/api/adapter/agent/order/create", map[string]any{
			"userId": userID, "sourceChannel": "101", "agentType": "mclaw", "avatarType": "preset",
			"avatarId": "ref_1_openclaw", "modelType": "recommended", "modelId": "blian_qwen38_max", "agentName": "个人图书馆助手",
		}, false)
		if err != nil {
			return nil, err
		}
		data, err = activity26AIData("MClaw创建代理", body)
		if err != nil {
			var business *ActivityBusinessError
			if errors.As(err, &business) {
				return nil, err
			}
			return nil, ErrActivity26OutcomeUnknown
		}
		created, valid := activity26CreationJSON(data)
		if !valid || created == nil {
			return nil, ErrActivity26OutcomeUnknown
		}
		if unavailable, known := activity26MClawUnavailable(created); !known {
			return nil, ErrActivity26OutcomeUnknown
		} else if unavailable {
			return &Activity26ActionResult{Message: "MClaw服务端报告缺少虚拟APIKEY，未继续创建或对话"}, nil
		}
		openclawID, unique = activity26CreationUniqueID(created)
		if !unique || openclawID == nil {
			return nil, ErrActivity26OutcomeUnknown
		}
	}
	// Use the existing plain Lingxi dialogue contract (caiyun_ai.go), adding
	// only the documented root openclawId and the runtime advert's sendMsg.
	body, err = api.activity26AIRawContext(ctx, "POST", "/api/outer/assistant/chat/v2/add", map[string]any{
		"userId": userID, "sessionId": "", "applicationType": "chat", "applicationId": "", "sourceChannel": "101", "openclawId": openclawID,
		"dialogueInput": map[string]any{
			"dialogue": prompt, "prompt": "只生成原创的静态图书馆页面，不添加或嵌入音乐、音轨、配乐、音频或第三方作品。",
			"inputTime":      time.Now().In(time.FixedZone("CST", 8*60*60)).Format("2006-01-02T15:04:05.000-07:00"),
			"enableForceLlm": false, "enableForceNetworkSearch": true, "enableModelThinking": false,
			"enableAllNetworkSearch": false, "enableKnowledgeAndNetworkSearch": false, "enableRegenerate": false,
			"versionInfo": map[string]any{"h5Version": "3.1.2"}, "extInfo": "{}", "sortInfo": map[string]any{},
			"toolSetting": map[string]any{"imageToolSetting": map[string]any{"enableLlmDescribe": true}}, "attachment": map[string]any{},
		},
	}, true)
	if err != nil {
		return nil, err
	}
	if err := activity26MClawChatAccepted(body); err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, errors.Join(ErrActivity26OutcomeUnknown, ctx.Err())
	}
	return &Activity26ActionResult{Performed: true, Message: "MClaw图书馆页面对话已受理，等待活动任务表确认"}, nil
}

func activity26MClawChatAccepted(body string) error {
	if len(body) > activity26CreationDataLimit {
		return ErrActivity26OutcomeUnknown
	}
	if json.Valid([]byte(body)) {
		if _, valid := activity26CreationJSON([]byte(body)); !valid {
			return ErrActivity26OutcomeUnknown
		}
		if _, err := activity26AIData("MClaw图书馆页面对话", body); err != nil {
			var business *ActivityBusinessError
			if errors.As(err, &business) {
				return err
			}
			return ErrActivity26OutcomeUnknown
		}
		return nil
	}
	accepted := false
	scanner := bufio.NewScanner(strings.NewReader(body))
	scanner.Buffer(make([]byte, 4096), 256<<10)
	lines := 0
	for scanner.Scan() {
		lines++
		if lines > 4096 {
			return ErrActivity26OutcomeUnknown
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, "id:") || strings.HasPrefix(line, "retry:") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			return ErrActivity26OutcomeUnknown
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			continue
		}
		if _, valid := activity26CreationJSON([]byte(payload)); !valid {
			return ErrActivity26OutcomeUnknown
		}
		if _, err := activity26AIData("MClaw图书馆页面对话", payload); err != nil {
			var business *ActivityBusinessError
			if !accepted && errors.As(err, &business) {
				return err
			}
			return ErrActivity26OutcomeUnknown
		}
		accepted = true
	}
	if scanner.Err() != nil || !accepted {
		return ErrActivity26OutcomeUnknown
	}
	return nil
}
