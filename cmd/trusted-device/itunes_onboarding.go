package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Laky-64/appleservices/icloud"
	"github.com/Laky-64/appleservices/internal/control"
	"github.com/Laky-64/appleservices/internal/httpcapture"
	"github.com/Laky-64/appleservices/internal/itunesstatus"
)

type usStoreOnboarder interface {
	CheckUSStoreOnboarding(context.Context, func() (string, error)) (*icloud.StoreOnboardingInfo, error)
	OnboardUSStore(context.Context, icloud.USStoreBillingAddress, func() (string, error)) (*icloud.StoreOnboardingInfo, error)
}

type trStoreOnboarder interface {
	CheckTRStoreOnboarding(context.Context, func() (string, error)) (*icloud.StoreOnboardingInfo, error)
	OnboardTRStore(context.Context, icloud.TRStoreBillingAddress, func() (string, error)) (*icloud.StoreOnboardingInfo, error)
}

var resolveUSOnboardingAddress = icloud.FetchAddrToolUSBillingAddress

const onboardingProxyMarkerFile = "onboarding-proxy.json"

// Only explicit onboarding may change network settings. Account summary
// checks are also used to look up the Store region.
func clearOnboardingProxyAfterITunes(dir string) bool {
	markerPath := filepath.Join(dir, onboardingProxyMarkerFile)
	hadMarker := false
	if _, err := os.Stat(markerPath); err == nil {
		hadMarker = true
		_ = os.Remove(markerPath)
	}
	hadEnv := strings.TrimSpace(os.Getenv("APPLESERVICES_SOCKS_PROXY")) != ""
	if hadMarker || hadEnv {
		_ = os.Unsetenv("APPLESERVICES_SOCKS_PROXY")
		return true
	}
	return false
}

func itunesOnboardingAction(ctx context.Context, dir, appleID, customJSON string, checkOnly bool, client usStoreOnboarder, code func() (string, error)) control.Result {
	return itunesOnboardingForCountry(ctx, dir, appleID, customJSON, "US", checkOnly, client, code)
}

func itunesOnboardingForCountry(ctx context.Context, dir, appleID, customJSON, country string, checkOnly bool, client any, code func() (string, error)) control.Result {
	var check func(context.Context, func() (string, error)) (*icloud.StoreOnboardingInfo, error)
	var onboard func(context.Context, icloud.USStoreBillingAddress, func() (string, error)) (*icloud.StoreOnboardingInfo, error)
	region := "美区"
	switch country {
	case "US":
		if c, ok := client.(usStoreOnboarder); ok {
			check, onboard = c.CheckUSStoreOnboarding, c.OnboardUSStore
		}
	case "TR":
		region = "土区"
		if c, ok := client.(trStoreOnboarder); ok {
			check, onboard = c.CheckTRStoreOnboarding, c.OnboardTRStore
		}
	default:
		return control.Result{Message: "不支持此 iTunes Store 地区", Stage: "itunes-onboard-country-input"}
	}
	if check == nil {
		return control.Result{Message: "请重新连接账号加载" + region + " iTunes 开通协议", Stage: "worker-upgrade-required"}
	}
	state, err := itunesstatus.Load(dir, appleID)
	if err != nil {
		if !os.IsNotExist(err) {
			return control.Result{Message: "无法读取 iTunes Store 状态", Stage: "itunes-onboard-state"}
		}
		state = &itunesstatus.State{AppleID: appleID}
	}
	state.TargetCountry = country
	state.Onboarded = false
	state.Phase = "checking"
	state.Message = "正在检查"
	if err := state.Save(dir); err != nil {
		return control.Result{Message: "无法保存 iTunes Store 检查状态", Stage: "itunes-onboard-state"}
	}

	queryCtx, done := context.WithTimeout(ctx, 170*time.Second)
	defer done()

	info, err := check(queryCtx, code)
	if err != nil || info == nil {
		return saveITunesFailure(dir, state, region+" iTunes Store 状态检查未完成", err)
	}
	state.CountryRegion, state.PaymentType = info.CountryRegion, info.PaymentType
	httpcapture.Observe("itunes", "itunes-summary", info.CountryRegion)
	if actual := icloud.StoreRegionCode(info.CountryRegion); actual != "" && actual != country {
		state.Phase = "blocked"
		state.Message = "账号当前地区为 " + info.CountryRegion + "，与所选" + region + "不一致；请先在 Apple 官方客户端完成转区"
		_ = state.Save(dir)
		return control.Result{Message: state.Message, Stage: "itunes-onboard-country-mismatch", StoreOnboarding: info}
	}
	if info.Ready {
		if icloud.StoreRegionCode(info.CountryRegion) != country {
			return saveITunesFailure(dir, state, region+" iTunes Store 地区尚未确认", nil)
		}
		state.Onboarded = true
		state.Phase = "ready"
		state.CountryRegion = info.CountryRegion
		state.PaymentType = info.PaymentType
		state.Message = "已开通"
		if err := state.Save(dir); err != nil {
			return control.Result{Message: "已核验开通，但状态未能保存，请重新检查", Stage: "itunes-onboard-state"}
		}
		msg := region + " iTunes Store 已开通"
		if !checkOnly && clearOnboardingProxyAfterITunes(dir) {
			msg += "，已自动切回本机网络 / Clash"
		}
		return control.Result{OK: true, Stage: "itunes-onboard-completed", Message: msg, StoreOnboarding: info}
	}
	if checkOnly {
		state.Onboarded = false
		state.Phase = "missing"
		state.CountryRegion = info.CountryRegion
		state.PaymentType = info.PaymentType
		state.Message = "未开通"
		_ = state.Save(dir)
		return control.Result{OK: true, Stage: "itunes-onboard-missing", Message: region + " iTunes Store 未开通", StoreOnboarding: info}
	}

	var addr icloud.USStoreBillingAddress
	if country == "TR" {
		addr, err = icloud.GenerateTRStoreBillingAddress("")
	} else {
		addr, err = resolveUSOnboardingAddress(queryCtx)
	}
	if err != nil {
		return saveITunesFailure(dir, state, region+"账单地址生成失败", err)
	}
	if strings.TrimSpace(customJSON) != "" {
		var custom icloud.USStoreBillingAddress
		if json.Unmarshal([]byte(customJSON), &custom) != nil {
			return saveITunesFailure(dir, state, region+"账单地址参数格式无效", &icloud.StorageError{Stage: "itunes-onboard-address-input"})
		}
		if custom.State != "" && custom.City == "" && custom.PostalCode == "" && custom.PhoneAreaCode == "" {
			generate := icloud.GenerateAddrToolUSBillingAddress
			if country == "TR" {
				generate = icloud.GenerateTRStoreBillingAddress
			}
			if stateAddr, stateErr := generate(custom.State); stateErr == nil {
				addr = stateAddr
			}
		}
		if custom.FirstName != "" {
			addr.FirstName = custom.FirstName
		}
		if custom.LastName != "" {
			addr.LastName = custom.LastName
		}
		if custom.Street1 != "" {
			addr.Street1 = custom.Street1
		}
		if custom.Street2 != "" {
			addr.Street2 = custom.Street2
		}
		if custom.City != "" {
			addr.City = custom.City
		}
		if custom.State != "" {
			addr.State = custom.State
		}
		if custom.PostalCode != "" {
			addr.PostalCode = custom.PostalCode
		}
		if custom.PhoneAreaCode != "" {
			addr.PhoneAreaCode = custom.PhoneAreaCode
		}
		if custom.PhoneNumber != "" {
			addr.PhoneNumber = custom.PhoneNumber
		}
	}

	info, err = onboard(queryCtx, addr, code)
	if err != nil || info == nil || !info.Ready || icloud.StoreRegionCode(info.CountryRegion) != country {
		if err == nil {
			return saveITunesFailure(dir, state, region+" iTunes Store 开通尚未通过回读验证", &icloud.StorageError{Stage: "itunes-onboard-summary-incomplete"})
		}
		return saveITunesFailure(dir, state, region+" iTunes Store 开通未完成", err)
	}
	state.Onboarded = true
	state.Phase = "ready"
	if info != nil {
		state.CountryRegion = info.CountryRegion
		state.PaymentType = info.PaymentType
	}
	state.Message = "已开通"
	if err := state.Save(dir); err != nil {
		return control.Result{Message: "已核验开通，但状态未能保存，请重新检查", Stage: "itunes-onboard-state"}
	}
	msg := region + " iTunes Store 账单地址与无付款方式已核验开通"
	httpcapture.Observe("itunes", "itunes-completed", info.CountryRegion)
	if clearOnboardingProxyAfterITunes(dir) {
		msg += "，已自动切回本机网络 / Clash"
	}
	return control.Result{OK: true, Stage: "itunes-onboard-completed", Message: msg, StoreOnboarding: info}
}

func saveITunesFailure(dir string, state *itunesstatus.State, message string, err error) control.Result {
	result := itunesOnboardingErrorResult(message, err)
	state.Onboarded, state.Phase = false, "blocked"
	state.Message = result.Message + " · " + result.Stage
	if result.HTTPStatus != 0 {
		state.Message += " · HTTP " + strconv.Itoa(result.HTTPStatus)
	}
	_ = state.Save(dir)
	return result
}

func itunesOnboardingErrorResult(message string, err error) control.Result {
	var regionError *icloud.StorageError
	if errors.As(err, &regionError) {
		switch regionError.Stage {
		case "storeauth-region-config":
			message += "：Apple 返回的商店配置与所选地区不符，已在提交登录凭据前停止"
		case "storeauth-country-mismatch":
			message += "：Apple 返回的登录会话不属于所选地区，未保存为成功会话"
		}
	}
	result := control.Result{Stage: "itunes-onboard-failed", Message: message}
	var failure *icloud.StorageError
	if errors.As(err, &failure) {
		result.Stage = failure.Stage
		result.HTTPStatus = failure.HTTPStatus
		result.AppleCode = failure.AppleCode
		result.AppleHint = failure.Hint
	}
	return result
}
