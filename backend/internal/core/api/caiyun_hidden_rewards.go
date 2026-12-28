package api

import (
	"fmt"
	"net/url"

	corehttp "caiyun/internal/core/http"
)

// hiddenRewardRequest keeps each activity's account headers on the same client.
func (api *CaiyunAPI) hiddenRewardRequest(method, endpoint string, payload interface{}, headers map[string]string) (*CaiyunResponse, error) {
	return api.marketJSONRequest(method, endpoint, payload, headers)
}

func (api *CaiyunAPI) HiddenSignTasks() (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("POST", Market7071URL+"/signin/page/signTask?mode=0", nil, nil)
}

func (api *CaiyunAPI) CloudPendingInfo() (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("GET", MobileMarketURL+"/signin/page/infoV3?client=app", nil, api.buildReceiveHeaders(""))
}

func (api *CaiyunAPI) OpenEmailSMSTaskInfo() (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("GET", MobileMarketURL+"/openemailsms-service/openEmailsms/getTaskInfo", nil, api.signInMarketHeaders("newsign_139mail"))
}

func (api *CaiyunAPI) ClaimOpenEmailSMSReward() (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("GET", MobileMarketURL+"/openemailsms-service/openEmailsms/reward", nil, api.signInMarketHeaders("newsign_139mail"))
}

func (api *CaiyunAPI) SpringGiftHome() (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("GET", MobileMarketURL+"/simple/springgift/home", nil, nil)
}

// Keep monthly writes single-shot, including redirects that could replay a POST.
func (api *CaiyunAPI) springGiftMutation(action string, payload interface{}) (*CaiyunResponse, error) {
	return api.marketJSONRequest("POST", MobileMarketURL+"/simple/springgift/"+action, payload, nil, corehttp.WithoutRetries(), corehttp.WithoutRedirects())
}

func (api *CaiyunAPI) RegisterSpringGiftTask() (*CaiyunResponse, error) {
	return api.springGiftMutation("task/register", map[string]interface{}{})
}

func (api *CaiyunAPI) DrawSpringGift() (*CaiyunResponse, error) {
	return api.springGiftMutation("lottery/draw", map[string]bool{"isClient": true})
}

// OpenSpringGiftBag is not part of the default hidden-rewards run: opening a bag
// would add a new automatic reward action with no existing opt-in or eligibility contract.
func (api *CaiyunAPI) OpenSpringGiftBag() (*CaiyunResponse, error) {
	return api.springGiftMutation("bag/open", map[string]bool{"isClient": true})
}

func (api *CaiyunAPI) SpringGiftPrizeList() (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("GET", MobileMarketURL+"/simple/springgift/prize/list", nil, nil)
}

func (api *CaiyunAPI) SpringGiftLotteryRecords(pageNo, pageSize int) (*CaiyunResponse, error) {
	if pageNo < 1 || pageSize < 1 {
		return nil, fmt.Errorf("月度福袋抽奖记录分页参数必须为正数")
	}
	endpoint := fmt.Sprintf("%s/simple/springgift/lottery/records?pageNo=%d&pageSize=%d", MobileMarketURL, pageNo, pageSize)
	return api.hiddenRewardRequest("GET", endpoint, nil, nil)
}

func (api *CaiyunAPI) UpgradeGiftPrizeRecord() (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("GET", MobileMarketURL+"/fivenewcomer/upgradeGifts/getPrizeRecord", nil, nil)
}

func (api *CaiyunAPI) ActivateUpgradeGift() (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("POST", MobileMarketURL+"/fivenewcomer/upgradeGifts/getPrize?smsCode=innerActivation", map[string]string{"smsCode": "innerActivation"}, nil)
}

func (api *CaiyunAPI) QueryUnclaimedPrize(marketName string) (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("GET", MobileMarketURL+"/api/prize/query?marketName="+url.QueryEscape(marketName), nil, nil)
}

func (api *CaiyunAPI) AcceptUnclaimedPrize(marketName string) (*CaiyunResponse, error) {
	return api.hiddenRewardRequest("POST", MobileMarketURL+"/api/prize/accept", map[string]string{"marketName": marketName}, nil)
}
