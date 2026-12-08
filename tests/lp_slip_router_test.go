package tests

// LP-SLIP-1: a router deposit used to take both amounts in full. The pool
// mints LP on the smaller side, so the surplus of the other side stayed in the
// pool for the other LPs. The router now takes only the amounts that match the
// pool's price (Uniswap V2 router, amountBOptimal); the rest never leaves the
// depositor.

import (
	"math/big"
	"testing"
	"vsc-node/lib/test_utils"
	"vsc-node/modules/db/vsc/contracts"
	ledger_db "vsc-node/modules/db/vsc/ledger"
	state_engine "vsc-node/modules/state-processing"

	"btc-mapping-contract/contract/constants"

	"github.com/stretchr/testify/require"
	dexcontracts "github.com/vsc-eco/dex-contracts"
	"github.com/vsc-eco/dex-contracts/contracts/types"
)

const (
	lpsOwner   = "hive:milo-hpr"
	lpsAlice   = "hive:alice"
	lpsDexId   = "vsc1Bjn53csDr6wUoYsjXiN9Nhadu458Tw9wvR"
	lpsRouter  = "vsc1Bpc3SgDqCRQxzeDrvV7T4XKV6BZuHmME5F"
	lpsMapping = "vsc1BpQYDaMwcfdsh9T7DSEHZvdma1XaSXMPPj"
)

// lpsSetup registers a router and one pool of (asset0, asset1), alphabetical.
// btcMapped makes asset0 BTC through the BTC mapping contract.
func lpsSetup(t *testing.T, asset0, asset1 string, btcMapped bool) (*test_utils.ContractTest, *RouterInfo) {
	t.Helper()
	ct := test_utils.NewContractTest()
	whitelistPendulum(&ct)
	t.Cleanup(func() { ct.DataLayer.Stop() })

	ct.RegisterContract(lpsDexId, lpsOwner, dexcontracts.DexWasm)
	ct.RegisterContract(lpsRouter, lpsOwner, dexcontracts.DexRouterV2Wasm)
	router := &RouterInfo{ct: &ct, id: lpsRouter}
	dex := &DexInfo{ct: &ct, id: lpsDexId}

	require.True(t, router.initRouterV2(t, lpsOwner).Success)
	if btcMapped {
		requireWasm(t, "btc-mapping", dexcontracts.BTCMappingWasm)
		ct.RegisterContract(lpsMapping, lpsOwner, dexcontracts.BTCMappingWasm)
	}
	// The owner's setup calls use up its free RC, after which rc_limit/1000 HBD
	// (10 HBD = 10,000 units at rc_limit 10,000) is held back from an HBD draw:
	// fund the owner above its seed by more than that.
	ct.Deposit(lpsOwner, 20_000, ledger_db.Asset("hbd"))
	init := types.InitParams{Asset0: asset0, Asset1: asset1, FeeBps: 30, RouterContract: lpsRouter}
	for _, a := range []string{asset0, asset1} {
		info := types.TokenInfo{Chain: "HIVE"}
		if btcMapped && a == "btc" {
			info = types.TokenInfo{Chain: "BTC", MappingContract: lpsMapping}
			init.Asset0MappingContract = lpsMapping
		}
		r := router.registerToken(t, lpsOwner, types.RegisterTokenParams{Name: a, TokenInfo: info})
		require.True(t, r.Success, "register %s: %s", a, r.ErrMsg)
	}
	r := router.registerPool(t, lpsOwner, types.RegisterPoolParams{Asset0: asset0, Asset1: asset1, DexContractId: lpsDexId})
	require.True(t, r.Success, "register pool: %s", r.ErrMsg)
	r = dex.initPool(t, lpsOwner, &init)
	require.True(t, r.Success, "init pool: %s", r.ErrMsg)
	return &ct, router
}

// lpsDeposit is a router deposit of up to amount0 / amount1, with transfer.allow
// intents for the native (HIVE/HBD) sides.
func lpsDeposit(t *testing.T, router *RouterInfo, caller, asset0, asset1, amount0, amount1, minLp string) *test_utils.ContractTestCallResult {
	t.Helper()
	intents := []contracts.Intent{}
	for _, s := range [][2]string{{asset0, amount0}, {asset1, amount1}} {
		if s[0] == "hive" || s[0] == "hbd" {
			intents = append(intents, contracts.Intent{
				Type: "transfer.allow",
				Args: map[string]string{"token": s[0], "limit": s[1]},
			})
		}
	}
	return router.execute(t, caller, &types.DexInstruction{
		Type: "deposit", Version: "1.0.0",
		Asset0: asset0, Asset1: asset1, Amount0: amount0, Amount1: amount1,
		Recipient: caller, MinLpOut: minLp,
	}, intents)
}

func lpsState(ct *test_utils.ContractTest, contract, key string) *big.Int {
	return new(big.Int).SetBytes([]byte(ct.StateGet(contract, key)))
}

// lpsPool returns the pool's reserves, total LP and caller's LP.
func lpsPool(ct *test_utils.ContractTest, who string) (r0, r1, tlp, lp int64) {
	return lpsState(ct, lpsDexId, types.KeyReserve0).Int64(),
		lpsState(ct, lpsDexId, types.KeyReserve1).Int64(),
		lpsState(ct, lpsDexId, types.KeyTotalLP).Int64(),
		lpsState(ct, lpsDexId, types.KeyLpPrefix+who).Int64()
}

// lpsSeedNative opens a HBD/HIVE pool at 100,000 HBD : 400,000 HIVE
// (1 HBD = 4 HIVE, 200,000 LP) and funds alice.
func lpsSeedNative(t *testing.T, aliceHbd, aliceHive int64) (*test_utils.ContractTest, *RouterInfo) {
	t.Helper()
	ct, router := lpsSetup(t, "hbd", "hive", false)
	ct.Deposit(lpsOwner, 100_000, ledger_db.Asset("hbd"))
	ct.Deposit(lpsOwner, 400_000, ledger_db.Asset("hive"))
	r := lpsDeposit(t, router, lpsOwner, "hbd", "hive", "100000", "400000", "")
	require.True(t, r.Success, "seed: %s", r.ErrMsg)
	ct.Deposit(lpsAlice, aliceHbd, ledger_db.Asset("hbd"))
	ct.Deposit(lpsAlice, aliceHive, ledger_db.Asset("hive"))
	return ct, router
}

func TestLpSlip_SurplusHiveStaysWithDepositor(t *testing.T) {
	ct, router := lpsSeedNative(t, 10_000, 50_000)

	// 10,000 HBD matches 40,000 HIVE; the other 10,000 HIVE is surplus.
	r := lpsDeposit(t, router, lpsAlice, "hbd", "hive", "10000", "50000", "")
	require.True(t, r.Success, "deposit: %s", r.ErrMsg)
	t.Logf("LP-SLIP-1 deposit rc_used=%d gas=%d", r.RcUsed, r.GasUsed)

	r0, r1, tlp, lp := lpsPool(ct, lpsAlice)
	require.Equal(t, int64(20_000), lp, "alice's LP: 10,000 of 100,000 HBD x 200,000 LP")
	require.Equal(t, int64(0), ct.GetBalance(lpsAlice, ledger_db.Asset("hbd")), "all of alice's HBD went in")
	require.Equal(t, int64(10_000), ct.GetBalance(lpsAlice, ledger_db.Asset("hive")),
		"alice keeps the 10,000 HIVE the pool's price did not need")
	require.Equal(t, []int64{110_000, 440_000, 220_000}, []int64{r0, r1, tlp},
		"the pool took only the matching amounts")
	require.Equal(t, int64(0), ct.GetBalance("contract:"+lpsRouter, ledger_db.Asset("hive")), "the router keeps nothing")
}

func TestLpSlip_SurplusHbdStaysWithDepositor(t *testing.T) {
	ct, router := lpsSeedNative(t, 20_000, 40_000)

	// 40,000 HIVE matches 10,000 HBD; the other 10,000 HBD is surplus.
	r := lpsDeposit(t, router, lpsAlice, "hbd", "hive", "20000", "40000", "")
	require.True(t, r.Success, "deposit: %s", r.ErrMsg)

	r0, r1, tlp, lp := lpsPool(ct, lpsAlice)
	require.Equal(t, int64(20_000), lp)
	require.Equal(t, int64(10_000), ct.GetBalance(lpsAlice, ledger_db.Asset("hbd")),
		"alice keeps the 10,000 HBD the pool's price did not need")
	require.Equal(t, int64(0), ct.GetBalance(lpsAlice, ledger_db.Asset("hive")))
	require.Equal(t, []int64{110_000, 440_000, 220_000}, []int64{r0, r1, tlp})
}

func TestLpSlip_MatchingDepositUnchanged(t *testing.T) {
	ct, router := lpsSeedNative(t, 10_000, 40_000)

	r := lpsDeposit(t, router, lpsAlice, "hbd", "hive", "10000", "40000", "20000")
	require.True(t, r.Success, "deposit: %s", r.ErrMsg)
	r0, r1, tlp, lp := lpsPool(ct, lpsAlice)
	require.Equal(t, []int64{110_000, 440_000, 220_000, 20_000}, []int64{r0, r1, tlp, lp})
	require.Equal(t, int64(0), ct.GetBalance(lpsAlice, ledger_db.Asset("hbd")))
	require.Equal(t, int64(0), ct.GetBalance(lpsAlice, ledger_db.Asset("hive")))
}

func TestLpSlip_FirstDepositSetsThePrice(t *testing.T) {
	ct, router := lpsSetup(t, "hbd", "hive", false)
	ct.Deposit(lpsAlice, 100_000, ledger_db.Asset("hbd"))
	ct.Deposit(lpsAlice, 400_000, ledger_db.Asset("hive"))

	r := lpsDeposit(t, router, lpsAlice, "hbd", "hive", "100000", "400000", "")
	require.True(t, r.Success, "first deposit: %s", r.ErrMsg)
	r0, r1, tlp, lp := lpsPool(ct, lpsAlice)
	require.Equal(t, []int64{100_000, 400_000, 200_000, 200_000}, []int64{r0, r1, tlp, lp})
}

func TestLpSlip_MinLpOutStillEnforced(t *testing.T) {
	ct, router := lpsSeedNative(t, 10_000, 50_000)

	// Matching amounts mint 20,000 LP; asking for one more must refuse.
	r := lpsDeposit(t, router, lpsAlice, "hbd", "hive", "10000", "50000", "20001")
	require.False(t, r.Success, "min_lp_out above the LP minted must refuse")
	require.Equal(t, int64(10_000), ct.GetBalance(lpsAlice, ledger_db.Asset("hbd")))
	require.Equal(t, int64(50_000), ct.GetBalance(lpsAlice, ledger_db.Asset("hive")))
}

func TestLpSlip_TooSmallForThePriceRefuses(t *testing.T) {
	ct, router := lpsSetup(t, "hbd", "hive", false)
	ct.Deposit(lpsOwner, 100, ledger_db.Asset("hbd"))
	ct.Deposit(lpsOwner, 1_000_000, ledger_db.Asset("hive"))
	require.True(t, lpsDeposit(t, router, lpsOwner, "hbd", "hive", "100", "1000000", "").Success)
	ct.Deposit(lpsAlice, 1, ledger_db.Asset("hbd"))
	ct.Deposit(lpsAlice, 5_000, ledger_db.Asset("hive"))

	// 1 HBD is worth 10,000 HIVE here and 5,000 HIVE matches half a unit of
	// HBD: there is no whole amount to take, so nothing is taken.
	r := lpsDeposit(t, router, lpsAlice, "hbd", "hive", "1", "5000", "")
	require.False(t, r.Success, "a deposit with no whole matching amount must refuse, not overpay")
	require.Contains(t, r.ErrMsg, "amount1 is too small for the pool's price")
	require.Equal(t, int64(1), ct.GetBalance(lpsAlice, ledger_db.Asset("hbd")))
	require.Equal(t, int64(5_000), ct.GetBalance(lpsAlice, ledger_db.Asset("hive")))
}

func TestLpSlip_TooSmallAmount0Refuses(t *testing.T) {
	ct, router := lpsSetup(t, "hbd", "hive", false)
	ct.Deposit(lpsOwner, 1_000_000, ledger_db.Asset("hbd"))
	ct.Deposit(lpsOwner, 100, ledger_db.Asset("hive"))
	require.True(t, lpsDeposit(t, router, lpsOwner, "hbd", "hive", "1000000", "100", "").Success)
	ct.Deposit(lpsAlice, 5_000, ledger_db.Asset("hbd"))
	ct.Deposit(lpsAlice, 1, ledger_db.Asset("hive"))

	// 5,000 HBD matches half a unit of HIVE here: nothing is taken.
	r := lpsDeposit(t, router, lpsAlice, "hbd", "hive", "5000", "1", "")
	require.False(t, r.Success)
	require.Contains(t, r.ErrMsg, "amount0 is too small for the pool's price")
	require.Equal(t, int64(5_000), ct.GetBalance(lpsAlice, ledger_db.Asset("hbd")))
	require.Equal(t, int64(1), ct.GetBalance(lpsAlice, ledger_db.Asset("hive")))
}

func TestLpSlip_UnevenRatioRoundsTheDrawDown(t *testing.T) {
	ct, router := lpsSeedNative(t, 10_000, 1_001)

	// 1,001 HIVE matches 250.25 HBD: the router draws 250, never 251.
	r := lpsDeposit(t, router, lpsAlice, "hbd", "hive", "10000", "1001", "")
	require.True(t, r.Success, "deposit: %s", r.ErrMsg)
	r0, r1, tlp, lp := lpsPool(ct, lpsAlice)
	require.Equal(t, int64(9_750), ct.GetBalance(lpsAlice, ledger_db.Asset("hbd")), "250 HBD drawn")
	require.Equal(t, int64(0), ct.GetBalance(lpsAlice, ledger_db.Asset("hive")))
	require.Equal(t, []int64{100_250, 401_001, 200_500, 500}, []int64{r0, r1, tlp, lp})
}

// The mapped side (BTC) moves by transferFrom against an allowance to the
// router: only the matching amount is pulled.
func TestLpSlip_MappedSurplusStaysWithDepositor(t *testing.T) {
	ct, router := lpsSetup(t, "btc", "hbd", true)

	approve := func(who string, amount string) {
		r := ct.Call(state_engine.TxVscCallContract{
			Self:       *basicSelf(t, who),
			ContractId: lpsMapping,
			Action:     "approve",
			Payload:    []byte(`{"spender":"contract:` + lpsRouter + `","amount":"` + amount + `"}`),
			RcLimit:    2000,
			Intents:    []contracts.Intent{},
			Caller:     who,
		})
		require.True(t, r.Success, "approve: %s", r.ErrMsg)
	}
	btcOf := func(who string) int64 { return lpsState(ct, lpsMapping, constants.BalancePrefix+who).Int64() }

	// Seed 1,000,000 sat : 500,000 HBD (1 sat = 0.5 HBD units).
	ct.StateSet(lpsMapping, constants.BalancePrefix+lpsOwner, formatUintAsBytes(t, 1_000_000))
	ct.Deposit(lpsOwner, 500_000, ledger_db.AssetHbd)
	approve(lpsOwner, "1000000")
	r := lpsDeposit(t, router, lpsOwner, "btc", "hbd", "1000000", "500000", "")
	require.True(t, r.Success, "seed: %s", r.ErrMsg)

	// Alice offers 300,000 sat but 100,000 HBD only matches 200,000 sat.
	ct.StateSet(lpsMapping, constants.BalancePrefix+lpsAlice, formatUintAsBytes(t, 300_000))
	// +20,000 HBD above the deposit: after her approve call the RC reserve
	// (see lpsSetup) applies to alice too.
	ct.Deposit(lpsAlice, 120_000, ledger_db.AssetHbd)
	approve(lpsAlice, "300000")
	r = lpsDeposit(t, router, lpsAlice, "btc", "hbd", "300000", "100000", "")
	require.True(t, r.Success, "deposit: %s", r.ErrMsg)

	r0, r1, _, _ := lpsPool(ct, lpsAlice)
	require.Equal(t, int64(100_000), btcOf(lpsAlice), "alice keeps the 100,000 sat the pool's price did not need")
	require.Equal(t, int64(20_000), ct.GetBalance(lpsAlice, ledger_db.AssetHbd), "all 100,000 HBD offered went in")
	require.Equal(t, []int64{1_200_000, 600_000}, []int64{r0, r1})
	require.Equal(t, int64(1_200_000), btcOf("contract:"+lpsDexId), "the pool holds exactly its reserve")
}
