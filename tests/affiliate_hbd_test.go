package tests

// AFFILIATE-HBD-1 (owner 12-18): the interface's fee (beneficiary/ref_bps) is
// taken once per swap, at the swap's HBD point, as Chainflip takes its broker
// fee in USDC: off an HBD input, off the HBD between two hops, or by the pool
// off an HBD output. Paid in HBD, never twice, never on a refund, at most
// 1,000 bps (THORChain's and Chainflip's cap).

import (
	"strconv"
	"strings"
	"testing"

	"github.com/CosmWasm/tinyjson"
	"github.com/stretchr/testify/require"
	dexcontracts "github.com/vsc-eco/dex-contracts"
	"github.com/vsc-eco/dex-contracts/contracts/types"

	"vsc-node/lib/test_utils"
	ledger_db "vsc-node/modules/db/vsc/ledger"

	"btc-mapping-contract/contract/constants"
)

const (
	afOwner    = "hive:milo-hpr"
	afTrader   = "hive:af-trader"
	afFeeTo    = "hive:altera.app"
	afBtcMap   = "vsc1BpQYDaMwcfdsh9T7DSEHZvdma1XaSXMPPj"
	afBtcPool  = "vsc1BquGPy8B766YpstdcL5cSF2GkWVVsVxJS3"
	afHivePool = "vsc1Bjn53csDr6wUoYsjXiN9Nhadu458Tw9wvR"
	afRouter   = "vsc1Bpc3SgDqCRQxzeDrvV7T4XKV6BZuHmME5F"
)

// setupAffiliate is the router with a HIVE/HBD pool (100,000 HIVE : 100,000
// HBD) and a BTC/HBD pool (1 BTC : 100,000 HBD), and a trader holding HIVE
// and HBD.
func setupAffiliate(t *testing.T) (*test_utils.ContractTest, *RouterInfo) {
	t.Helper()
	requireWasm(t, "btc-mapping", dexcontracts.BTCMappingWasm)
	requireWasm(t, "dex-router-v2", dexcontracts.DexRouterV2Wasm)
	requireWasm(t, "dex", dexcontracts.DexWasm)
	ct := test_utils.NewContractTest()
	whitelistPendulum(&ct)
	t.Cleanup(func() { ct.DataLayer.Stop() })
	ct.RegisterContract(afBtcMap, afOwner, dexcontracts.BTCMappingWasm)
	ct.RegisterContract(afBtcPool, afOwner, dexcontracts.DexWasm)
	ct.RegisterContract(afHivePool, afOwner, dexcontracts.DexWasm)
	ct.RegisterContract(afRouter, afOwner, dexcontracts.DexRouterV2Wasm)
	router := &RouterInfo{ct: &ct, id: afRouter}
	r := router.registerToken(t, afOwner, types.RegisterTokenParams{Name: "BTC", TokenInfo: types.TokenInfo{Chain: "BTC", MappingContract: afBtcMap}})
	require.True(t, r.Success, "register BTC: %s", r.Ret)
	for _, name := range []string{"HBD", "HIVE"} {
		r = router.registerToken(t, afOwner, types.RegisterTokenParams{Name: name, TokenInfo: types.TokenInfo{Chain: "HIVE"}})
		require.True(t, r.Success, "register %s: %s", name, r.Ret)
	}
	r = router.registerPool(t, afOwner, types.RegisterPoolParams{Asset0: "btc", Asset1: "hbd", DexContractId: afBtcPool})
	require.True(t, r.Success, "register btc/hbd: %s", r.Ret)
	r = router.registerPool(t, afOwner, types.RegisterPoolParams{Asset0: "hive", Asset1: "hbd", DexContractId: afHivePool})
	require.True(t, r.Success, "register hive/hbd: %s", r.Ret)

	btc := &DexInfo{ct: &ct, id: afBtcPool}
	r = btc.initPool(t, afOwner, &types.InitParams{Asset0: "btc", Asset1: "hbd", FeeBps: 100, Asset0MappingContract: afBtcMap, RouterContract: afRouter})
	require.True(t, r.Success, "init btc/hbd: %s: %s", r.Err, r.ErrMsg)
	ct.StateSet(afBtcMap, constants.BalancePrefix+afOwner, formatUintAsBytes(t, 2_00000000))
	ct.StateSet(afBtcMap, constants.AllowancePrefix+afOwner+constants.DirPathDelimiter+"contract:"+afBtcPool, formatUintAsBytes(t, 2_00000000))
	r = btc.addLiquidity(t, afOwner, 1_00000000, 100000_000)
	require.True(t, r.Success, "add btc/hbd: %s: %s", r.Err, r.ErrMsg)

	hive := &DexInfo{ct: &ct, id: afHivePool}
	r = hive.initPool(t, afOwner, &types.InitParams{Asset0: "hbd", Asset1: "hive", FeeBps: 100, RouterContract: afRouter})
	require.True(t, r.Success, "init hive/hbd: %s: %s", r.Err, r.ErrMsg)
	r = hive.addLiquidity(t, afOwner, 100000_000, 100000_000)
	require.True(t, r.Success, "add hive/hbd: %s: %s", r.Err, r.ErrMsg)

	ct.Deposit(afTrader, 50_000_000, ledger_db.Asset("hive"))
	ct.Deposit(afTrader, 50_000_000, ledger_db.Asset("hbd"))
	return &ct, router
}

func afSwap(in, out, amount string, bps uint64) *types.DexInstruction {
	to := afFeeTo
	return &types.DexInstruction{Type: "swap", Version: "1.0.0", AssetIn: in, AssetOut: out, AmountIn: amount,
		Recipient: afTrader, Beneficiary: &to, RefBps: &bps}
}

// poolSwapLog reads a pool's "swap|in=|out=|ai=|ao=|to=" log: amount in and out.
func poolSwapLog(t *testing.T, r *test_utils.ContractTestCallResult, pool string) (int64, int64) {
	t.Helper()
	for _, l := range r.Logs[pool].Logs {
		if !strings.HasPrefix(l, "swap|") {
			continue
		}
		var ai, ao int64 = -1, -1
		for _, f := range strings.Split(l, "|") {
			if v, ok := strings.CutPrefix(f, "ai="); ok {
				ai = atoi(t, v)
			}
			if v, ok := strings.CutPrefix(f, "ao="); ok {
				ao = atoi(t, v)
			}
		}
		require.True(t, ai >= 0 && ao >= 0, "swap log %q", l)
		return ai, ao
	}
	t.Fatalf("no swap log from %s: %v", pool, r.Logs[pool].Logs)
	return 0, 0
}

// feeLogs are the router's afee lines.
func feeLogs(r *test_utils.ContractTestCallResult) []string {
	var out []string
	for _, l := range r.Logs[afRouter].Logs {
		if strings.HasPrefix(l, "afee|") {
			out = append(out, l)
		}
	}
	return out
}

func amountOut(t *testing.T, r *test_utils.ContractTestCallResult) int64 {
	t.Helper()
	var res types.SwapResult
	require.NoError(t, tinyjson.Unmarshal([]byte(r.Ret), &res))
	return atoi(t, res.AmountOut)
}

func btcBalance(t *testing.T, ct *test_utils.ContractTest, who string) int64 {
	t.Helper()
	b := ct.StateGet(afBtcMap, constants.BalancePrefix+who)
	if len(b) == 0 {
		return 0
	}
	var buf [8]byte
	copy(buf[8-len(b):], b)
	v := int64(0)
	for _, x := range buf {
		v = v<<8 | int64(x)
	}
	return v
}

// Two hops (HIVE -> HBD -> BTC): the fee comes off the HBD between the hops,
// once, in HBD; the second pool gets the rest; nothing is paid in BTC.
func TestAffiliateHBD_TwoHopPaysOnceInHbdBetweenTheHops(t *testing.T) {
	ct, router := setupAffiliate(t)
	r := router.executeRc(t, afTrader, afSwap("hive", "btc", "5000000", 25), hiveAllow("hive", "5000000"), 20000)
	require.True(t, r.Success, "%s: %s", r.Err, r.ErrMsg)
	_, hop1Out := poolSwapLog(t, r, afHivePool)
	hop2In, _ := poolSwapLog(t, r, afBtcPool)
	fee := hop1Out * 25 / 10000
	require.Greater(t, fee, int64(0))
	require.Equal(t, fee, ct.GetBalance(afFeeTo, "hbd"), "the fee is 25 bps of the HBD between the hops, paid in HBD")
	require.Equal(t, hop1Out-fee, hop2In, "the second pool gets the rest")
	require.Equal(t, int64(0), btcBalance(t, ct, afFeeTo), "nothing is paid in BTC: the fee is not taken twice")
	require.Equal(t, []string{"afee|t=" + afFeeTo + "|a=hbd|f=" + strconv.FormatInt(fee, 10)}, feeLogs(r))
	require.Equal(t, int64(0), ct.GetBalance("contract:"+afRouter, "hbd"), "the router keeps no HBD")
	t.Logf("HIVE->BTC: hop1 %d HBD, fee %d, user %d sats, rc %d", hop1Out, fee, amountOut(t, r), r.RcUsed)
}

// HBD in: the fee comes off the input before the pool.
func TestAffiliateHBD_HbdInputPaysBeforeThePool(t *testing.T) {
	ct, router := setupAffiliate(t)
	before := ct.GetBalance(afTrader, "hbd")
	r := router.execute(t, afTrader, afSwap("hbd", "hive", "400000", 25), hiveAllow("hbd", "400000"))
	require.True(t, r.Success, "%s: %s", r.Err, r.ErrMsg)
	poolIn, _ := poolSwapLog(t, r, afHivePool)
	require.Equal(t, int64(1000), ct.GetBalance(afFeeTo, "hbd"), "25 bps of 400,000")
	require.Equal(t, int64(399000), poolIn, "the pool swaps the input less the fee")
	require.Equal(t, before-400000, ct.GetBalance(afTrader, "hbd"), "the trader paid exactly amount_in")
	require.Equal(t, int64(0), ct.GetBalance(afFeeTo, "hive"), "nothing is paid in HIVE")
	require.Len(t, feeLogs(r), 1)
}

// HBD out: the pool takes the fee from its HBD output (its referral), the
// router takes none.
func TestAffiliateHBD_HbdOutputThePoolTakesIt(t *testing.T) {
	ct, router := setupAffiliate(t)
	r := router.execute(t, afTrader, afSwap("hive", "hbd", "400000", 25), hiveAllow("hive", "400000"))
	require.True(t, r.Success, "%s: %s", r.Err, r.ErrMsg)
	_, gross := poolSwapLog(t, r, afHivePool) // the pool logs the user's amount
	fee := ct.GetBalance(afFeeTo, "hbd")
	require.Greater(t, fee, int64(0))
	require.Equal(t, gross, amountOut(t, r))
	require.Equal(t, (gross+fee)*25/10000, fee, "25 bps of the pool's output before the fee")
	require.Empty(t, feeLogs(r), "the router took nothing: one fee, the pool's")
	require.Equal(t, int64(0), ct.GetBalance(afFeeTo, "hive"))
}

// The fee comes before min_amount_out: a minimum the swap meets only without
// the fee fails, and the input is not taken.
func TestAffiliateHBD_MinAmountOutIsAfterTheFee(t *testing.T) {
	_, router := setupAffiliate(t)
	r := router.executeRc(t, afTrader, afSwap("hive", "btc", "5000000", 0), hiveAllow("hive", "5000000"), 20000)
	require.True(t, r.Success, "%s: %s", r.Err, r.ErrMsg)
	noFee := amountOut(t, r)

	ct2, router2 := setupAffiliate(t)
	hiveBefore := ct2.GetBalance(afTrader, "hive")
	in := afSwap("hive", "btc", "5000000", 25)
	min := strconv.FormatInt(noFee, 10)
	in.MinAmountOut = &min
	r = router2.executeRc(t, afTrader, in, hiveAllow("hive", "5000000"), 20000)
	require.False(t, r.Success, "the fee leaves less than the fee-free output")
	require.Contains(t, r.Err+" "+r.ErrMsg, "slippage")
	require.Equal(t, hiveBefore, ct2.GetBalance(afTrader, "hive"), "nothing was taken")
	require.Equal(t, int64(0), ct2.GetBalance(afFeeTo, "hbd"), "no fee on a swap that did not run")
}

func TestAffiliateHBD_CapAndRefusals(t *testing.T) {
	self := "contract:" + afRouter
	bad := "not an address"
	cases := []struct {
		name string
		mod  func(*types.DexInstruction)
		ok   bool
		msg  string
	}{
		{"1000 bps is the cap", func(i *types.DexInstruction) { v := uint64(1000); i.RefBps = &v }, true, ""},
		{"1001 bps is refused", func(i *types.DexInstruction) { v := uint64(1001); i.RefBps = &v }, false, "ref_bps 1001 is above 1000"},
		{"no beneficiary", func(i *types.DexInstruction) { i.Beneficiary = nil }, false, "ref_bps needs a beneficiary"},
		{"blank beneficiary", func(i *types.DexInstruction) { e := "  "; i.Beneficiary = &e }, false, "ref_bps needs a beneficiary"},
		{"bad beneficiary", func(i *types.DexInstruction) { i.Beneficiary = &bad }, false, "beneficiary address"},
		{"the router itself", func(i *types.DexInstruction) { i.Beneficiary = &self }, false, "beneficiary cannot be the router"},
		{"0 bps is no fee", func(i *types.DexInstruction) { v := uint64(0); i.RefBps = &v }, true, ""},
		{"no ref_bps is no fee", func(i *types.DexInstruction) { i.RefBps = nil; i.Beneficiary = &bad }, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ct, router := setupAffiliate(t)
			hiveBefore := ct.GetBalance(afTrader, "hive")
			in := afSwap("hive", "btc", "5000000", 25)
			tc.mod(in)
			r := router.executeRc(t, afTrader, in, hiveAllow("hive", "5000000"), 20000)
			if !tc.ok {
				require.False(t, r.Success)
				require.Contains(t, r.Err+" "+r.ErrMsg, tc.msg)
				require.Equal(t, hiveBefore, ct.GetBalance(afTrader, "hive"), "nothing was taken")
				return
			}
			require.True(t, r.Success, "%s: %s", r.Err, r.ErrMsg)
			if in.RefBps == nil || *in.RefBps == 0 {
				require.Empty(t, feeLogs(r))
				require.Equal(t, int64(0), ct.GetBalance(afFeeTo, "hbd"))
			} else {
				_, hop1Out := poolSwapLog(t, r, afHivePool)
				require.Equal(t, hop1Out*1000/10000, ct.GetBalance(afFeeTo, "hbd"))
			}
		})
	}
}

// A Hive-return swap that pays out pays the fee; one that fails goes back to
// Hive whole, fee and all (THORChain: never on a refund).
func TestAffiliateHBD_HiveReturnRefundCarriesNoFee(t *testing.T) {
	huge := "999999999"
	for _, fails := range []bool{false, true} {
		ct, router := setupAffiliate(t)
		in := afSwap("hive", "btc", "5000000", 25)
		in.ReturnAddress = &types.ReturnAddress{Chain: "HIVE", Address: afTrader}
		if fails {
			in.MinAmountOut = &huge
		}
		hiveBefore := ct.GetBalance(afTrader, "hive")
		r := router.executeRc(t, afTrader, in, hiveAllow("hive", "5000000"), 30000)
		require.True(t, r.Success, "%s: %s", r.Err, r.ErrMsg)
		require.Equal(t, hiveBefore-5000000, ct.GetBalance(afTrader, "hive"))
		if fails {
			require.True(t, hasLog(r, afRouter, "swaprefund|t="+afTrader+"|a=hive|d=5000000|"), "refund: %v", r.Logs[afRouter].Logs)
			require.Equal(t, int64(0), ct.GetBalance(afFeeTo, "hbd"), "a refund pays no fee")
			require.Empty(t, feeLogs(r))
		} else {
			require.False(t, hasLog(r, afRouter, "swaprefund"))
			require.Greater(t, ct.GetBalance(afFeeTo, "hbd"), int64(0), "the swap paid the fee")
			require.Len(t, feeLogs(r), 1)
		}
		require.Equal(t, int64(0), ct.GetBalance("contract:"+afRouter, "hbd"))
		require.Equal(t, int64(0), ct.GetBalance("contract:"+afRouter, "hive"))
	}
}

// RC: what the fee adds on each route (for the owner's cost table).
func TestAffiliateHBD_RcCost(t *testing.T) {
	for _, route := range [][3]string{{"hive", "btc", "5000000"}, {"hbd", "hive", "400000"}, {"hive", "hbd", "400000"}} {
		var used [2]int64
		for i, bps := range []uint64{0, 25} {
			_, router := setupAffiliate(t)
			r := router.executeRc(t, afTrader, afSwap(route[0], route[1], route[2], bps), hiveAllow(route[0], route[2]), 20000)
			require.True(t, r.Success, "%s: %s", r.Err, r.ErrMsg)
			used[i] = int64(r.RcUsed)
		}
		t.Logf("%s->%s: rc %d without the fee, %d with (+%d)", route[0], route[1], used[0], used[1], used[1]-used[0])
	}
}
