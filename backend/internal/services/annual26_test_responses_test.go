package services

func annual26MetadataFixture(path string) (string, bool) {
	switch path {
	case "/ycloud/mcmm/aidou/query":
		return `{"code":0,"result":{"aiDouNum":0}}`, true
	case "/ycloud/mcmm/aidou/signStatus":
		return `{"code":0,"result":{"monthSignedDays":0,"days":[]}}`, true
	case "/activity-task-server/api/user/mine/task/list":
		return `{"code":0,"data":{"taskList":[]}}`, true
	case "/ycloud/signin/page/getUserClearCloudVo":
		return `{"code":0,"result":{"cloudNum":0,"clearTime":0,"currTime":0}}`, true
	case "/activity-prizepool-server/api/user/prize/pool/record/page":
		return `{"code":0,"data":{"list":[]}}`, true
	default:
		return "", false
	}
}
