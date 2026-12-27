package api

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// GetProductList 获取商品列表
func (api *CaiyunAPI) GetProductList() (*CaiyunResponse, error) {
	return api.GetProductListContext(context.Background())
}

// GetProductListContext gets products while allowing callers to cancel device
// initialization and the upstream HTTP request.
func (api *CaiyunAPI) GetProductListContext(ctx context.Context) (*CaiyunResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	const productListURL = "https://m.mcloud.139.com/ycloud/signin/page/exchangeList?client=app&clientVersion=" + ExchangeClientVersion

	resp, err := api.client.GetWithContext(ctx, productListURL, map[string]string{
		"showloading":     "true",
		"Accept-Encoding": "gzip, deflate",
	})
	if err != nil {
		return nil, err
	}

	body, err := api.client.ReadResponseBody(resp)
	if err != nil {
		return nil, err
	}

	var result CaiyunResponse
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("解析商品列表响应失败: %w, body: %s", err, body)
	}

	return &result, nil
}
