package tests

// AUTO-LIST-1: tokens and pools that list themselves. Every rule of list_token,
// list_pool and the check on each swap and deposit, with the real token, pool and
// router builds. Needs a node with contracts.info (consensus 0.21.0).

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ipfs/go-cid"
	"github.com/multiformats/go-multihash"
	"github.com/stretchr/testify/require"

	dexcontracts "github.com/vsc-eco/dex-contracts"

	"vsc-node/lib/test_utils"
	"vsc-node/modules/common"
	"vsc-node/modules/common/consensusversion"
	"vsc-node/modules/db/vsc/contracts"
	ledger_db "vsc-node/modules/db/vsc/ledger"
	pendulum "vsc-node/modules/incentive-pendulum"
	pendulumoracle "vsc-node/modules/incentive-pendulum/oracle"
	state_engine "vsc-node/modules/state-processing"
	wasm_context "vsc-node/modules/wasm/context"
	wasm_runtime "vsc-node/modules/wasm/runtime"
)

const (
	slDao    = "hive:vsc.dao"
	slIssuer = "hive:issuer"
	slBob    = "hive:bob"
)

// Contract ids as the node makes them: the pool checks the shape of its router's.
var (
	slRouter = common.ContractId("router", 0)
	slHeList = common.ContractId("helist", 0)
	slHive   = common.ContractId("hivepool", 0) // the DAO's HBD/HIVE pool
	slToken  = common.ContractId("token", 0)
	slPool   = common.ContractId("pool", 0)
	slOther  = common.ContractId("other", 0)
	slSecond = common.ContractId("second", 0)
)

func wasmBuild(t *testing.T, code []byte) string {
	t.Helper()
	mh, err := multihash.Sum(code, multihash.SHA2_256, -1)
	require.NoError(t, err)
	return "go:" + cid.NewCidV1(cid.Raw, mh).String()
}

type slWorld struct {
	t  *testing.T
	ct *test_utils.ContractTest
}

func (w slWorld) call(caller, contract, action, payload string, intents ...contracts.Intent) *test_utils.ContractTestCallResult {
	w.t.Helper()
	w.ct.Deposit(caller, 50_000, ledger_db.Asset("hbd")) // RC
	r := w.ct.Call(state_engine.TxVscCallContract{Self: *basicSelf(w.t, caller), Caller: caller, ContractId: contract,
		Action: action, Payload: []byte(payload), RcLimit: 20_000, Intents: intents})
	return &r
}

func (w slWorld) ok(r *test_utils.ContractTestCallResult) *test_utils.ContractTestCallResult {
	w.t.Helper()
	require.True(w.t, r.Success, "%s: %s", r.Err, r.ErrMsg)
	return r
}

func (w slWorld) refused(r *test_utils.ContractTestCallResult, why string) {
	w.t.Helper()
	require.False(w.t, r.Success, "must be refused: %s", why)
	require.Contains(w.t, r.ErrMsg, why)
}

// slSetup: the DAO's router with an HBD/HIVE pool of its own, listing open, the
// nopause token build approved, and the live pool build approved on the node.
func slSetup(t *testing.T) slWorld {
	t.Helper()
	requireWasm(t, "magi-token-nopause", dexcontracts.TokenNoPauseWasm)
	requireWasm(t, "magi-token", dexcontracts.TokenWasm)
	ct := test_utils.NewContractTest()
	t.Cleanup(func() { ct.DataLayer.Stop() })
	ct.Version = consensusversion.V0_21_0 // every rule a node has when this goes live
	ct.PoolBuilds = []wasm_context.ContractBuild{{Runtime: "go", Code: strings.TrimPrefix(wasmBuild(t, dexcontracts.DexWasm), "go:")}}
	ct.SetPendulumGeometry(pendulumoracle.GeometryOutputs{OK: true, V: 1_000_000, P: 500_000, E: 1_000_000, T: 1_000_000, SBps: pendulum.BpsScale}, []string{slHive})
	w := slWorld{t, &ct}
	ct.RegisterContract(slRouter, slDao, dexcontracts.DexRouterV2Wasm)
	ct.RegisterContract(slHive, slDao, dexcontracts.DexWasm)
	ct.RegisterContract(slHeList, slDao, dexcontracts.TokenWasm) // stands in for the HE list: only its state is read
	w.ok(w.call(slDao, slRouter, "init", ""))
	for _, a := range []string{"hbd", "hive"} {
		w.ok(w.call(slDao, slRouter, "register_token", `{"name":"`+a+`","chain":"HIVE"}`))
	}
	w.ok(w.call(slDao, slHive, "init", `{"asset0":"hbd","asset1":"hive","fee_bps":8,"router_contract":"`+slRouter+`"}`))
	w.ok(w.call(slDao, slRouter, "register_pool", `{"asset0":"hbd","asset1":"hive","dex_contract_id":"`+slHive+`"}`))
	ct.Deposit(slDao, 5_000_000, ledger_db.Asset("hbd"))
	ct.Deposit(slDao, 5_000_000, ledger_db.Asset("hive"))
	w.ok(w.call(slDao, slHive, "add_liquidity", `{"amount0":"1000000","amount1":"1000000","recipient":"`+slDao+`"}`, slAllow("hbd", "1000.000"), slAllow("hive", "1000.000")))
	w.ok(w.call(slDao, slRouter, "set_he_list", `{"contract":"`+slHeList+`"}`))
	w.ok(w.call(slDao, slRouter, "set_token_build", `{"build":"`+wasmBuild(t, dexcontracts.TokenNoPauseWasm)+`","approved":true}`))
	w.ok(w.call(slDao, slRouter, "set_listing_open", `{"open":true}`))
	return w
}

func slAllow(token, limit string) contracts.Intent {
	return contracts.Intent{Type: "transfer.allow", Args: map[string]string{"token": token, "limit": limit}}
}

// token deploys, inits and mints a token of the given build.
func (w slWorld) token(id, symbol string, code []byte) {
	w.t.Helper()
	w.ct.RegisterContract(id, slIssuer, code)
	w.ok(w.call(slIssuer, id, "init", `{"name":"`+symbol+` token","symbol":"`+symbol+`","decimals":3,"maxSupply":"1000000000000"}`))
	w.ok(w.call(slIssuer, id, "mint", `{"amount":"1000000000"}`))
}

func (w slWorld) list(caller, name, id string) *test_utils.ContractTestCallResult {
	w.t.Helper()
	return w.call(caller, slRouter, "list_token", `{"name":"`+name+`","contract":"`+id+`"}`)
}

func (w slWorld) approve(caller, name, id string) *test_utils.ContractTestCallResult {
	w.t.Helper()
	return w.call(caller, slRouter, "approve_listing", `{"name":"`+name+`","contract":"`+id+`"}`)
}

func (w slWorld) decline(caller, name, id, reason string) *test_utils.ContractTestCallResult {
	w.t.Helper()
	raw, err := json.Marshal(map[string]string{"name": name, "contract": id, "reason": reason})
	require.NoError(w.t, err)
	return w.call(caller, slRouter, "decline_listing", string(raw))
}

// pool deploys and inits an HBD pool for a token contract.
func (w slWorld) pool(id, name, token string) {
	w.t.Helper()
	w.ct.RegisterContract(id, slIssuer, dexcontracts.DexWasm)
	w.ok(w.call(slIssuer, id, "init", fmt.Sprintf(`{"asset0":"hbd","asset1":"%s","asset1_mapping_contract":"%s","fee_bps":8,"router_contract":"%s"}`, name, token, slRouter)))
}

func (w slWorld) listPool(caller, name, id string) *test_utils.ContractTestCallResult {
	w.t.Helper()
	return w.call(caller, slRouter, "list_pool", `{"token":"`+name+`","pool":"`+id+`"}`)
}

// queue submits an update that has not activated yet, as the node records it.
func (w slWorld) queue(id string, code []byte) {
	w.t.Helper()
	w.ct.IncrementBlocks(1)
	db := w.ct.ContractDb.(*test_utils.MockContractDb)
	db.History[id] = append(db.History[id], contracts.ContractVersion{
		Code: strings.TrimPrefix(wasmBuild(w.t, code), "go:"), Runtime: wasm_runtime.Go,
		CreationHeight: w.ct.BlockHeight, ActivationHeight: w.ct.BlockHeight + 57_600,
	})
}

func (w slWorld) cancelQueued(id string) {
	db := w.ct.ContractDb.(*test_utils.MockContractDb)
	db.History[id] = db.History[id][:len(db.History[id])-1]
}

func (w slWorld) swap(caller, in, out, amount string) *test_utils.ContractTestCallResult {
	w.t.Helper()
	var intents []contracts.Intent
	if in == "hbd" || in == "hive" {
		intents = append(intents, slAllow(in, "1000.000"))
	}
	return w.call(caller, slRouter, "execute", fmt.Sprintf(`{"type":"swap","version":"1.0.0","asset_in":"%s","asset_out":"%s","amount_in":"%s","min_amount_out":"1","recipient":"%s"}`, in, out, amount, caller), intents...)
}

func (w slWorld) deposit(caller, name, hbd, token, minLp string) *test_utils.ContractTestCallResult {
	w.t.Helper()
	min := ""
	if minLp != "" {
		min = `"min_lp_out":"` + minLp + `",`
	}
	return w.call(caller, slRouter, "execute", fmt.Sprintf(`{"type":"deposit","version":"1.0.0","asset0":"hbd","asset1":"%s","amount0":"%s","amount1":"%s",%s"recipient":"%s"}`, name, hbd, token, min, caller), slAllow("hbd", "100000.000"))
}

func (w slWorld) withdraw(caller, name, lp string) *test_utils.ContractTestCallResult {
	w.t.Helper()
	return w.call(caller, slRouter, "execute", fmt.Sprintf(`{"type":"withdrawal","version":"1.0.0","asset0":"hbd","asset1":"%s","lp_amount":"%s","recipient":"%s"}`, name, lp, caller))
}

// slLive: "newcoin" listed, approved, with a listed pool of 1,000,000 + 1,000,000
// that the issuer put in through the router.
func slLive(t *testing.T) slWorld {
	w := slSetup(t)
	w.token(slToken, "NEWCOIN", dexcontracts.TokenNoPauseWasm)
	w.ok(w.list(slIssuer, "newcoin", slToken))
	w.ok(w.approve(slDao, "newcoin", slToken))
	w.pool(slPool, "newcoin", slToken)
	w.ok(w.listPool(slIssuer, "newcoin", slPool))
	w.ok(w.call(slIssuer, slToken, "approve", `{"spender":"contract:`+slRouter+`","amount":"900000000"}`))
	w.ct.Deposit(slIssuer, 5_000_000, ledger_db.Asset("hbd"))
	w.ok(w.deposit(slIssuer, "newcoin", "1000000", "1000000", "1000000"))
	w.ct.Deposit(slBob, 5_000_000, ledger_db.Asset("hbd"))
	w.ct.Deposit(slBob, 5_000_000, ledger_db.Asset("hive"))
	return w
}

func slBalance(w slWorld, account string) string {
	return w.ok(w.call(slBob, slToken, "balanceOf", `{"account":"`+account+`"}`)).Ret
}

// A no is written down for the owner, takes nothing from them, and is not the end.
func TestSelfListing_DeclinedWithAReason(t *testing.T) {
	w := slSetup(t)
	w.token(slToken, "NEWCOIN", dexcontracts.TokenNoPauseWasm)
	no, pend := "lst-no-newcoin-"+slToken, "lst-pend-newcoin-"+slToken
	const why = "Too close to the name of a project (see newcoin.io = 2019)."

	w.refused(w.decline(slDao, "newcoin", slToken, why), "no pending listing")
	w.ok(w.list(slIssuer, "newcoin", slToken))
	w.refused(w.decline(slIssuer, "newcoin", slToken, why), "contract owner")
	w.refused(w.decline(slDao, "newcoin", slOther, why), "no pending listing")
	for _, bad := range []string{"", "a|b", "line\nbreak", "\u00e9", strings.Repeat("x", 281)} {
		w.refused(w.decline(slDao, "newcoin", slToken, bad), "the reason needs")
	}
	require.Equal(t, "1", w.ct.StateGet(slRouter, pend))

	r := w.ok(w.decline(slDao, "newcoin", slToken, why))
	t.Logf("VERDICT decline_listing: %d RC, log %v", r.RcUsed, r.Logs)
	require.Contains(t, fmt.Sprint(r.Logs), "lst_no|n=newcoin|c="+slToken+"|why="+why)
	require.Equal(t, why, w.ct.StateGet(slRouter, no))
	require.Empty(t, w.ct.StateGet(slRouter, pend))
	require.Empty(t, w.ct.StateGet(slRouter, "asset-newcoin"))
	w.refused(w.decline(slDao, "newcoin", slToken, why), "no pending listing")
	w.refused(w.listPool(slIssuer, "newcoin", slPool), "not a self-listed token")
	w.ok(w.call(slIssuer, slToken, "transfer", `{"to":"`+slBob+`","amount":"5"}`))

	// Asking again clears it.
	w.ok(w.list(slIssuer, "newcoin", slToken))
	require.Empty(t, w.ct.StateGet(slRouter, no))
	require.Equal(t, "1", w.ct.StateGet(slRouter, pend))

	// And the DAO can change its mind without the owner.
	w.ok(w.decline(slDao, "newcoin", slToken, "x"))
	w.ok(w.approve(slDao, "newcoin", slToken))
	require.Empty(t, w.ct.StateGet(slRouter, no))
	require.Contains(t, w.ct.StateGet(slRouter, "asset-newcoin"), slToken)
	w.refused(w.decline(slDao, "newcoin", slToken, "x"), "no pending listing")
	w.refused(w.approve(slDao, "newcoin", slToken), "no pending listing")

	// A declined token does not come in through another one's yes, or past the checks.
	w.token(slOther, "OTHER", dexcontracts.TokenNoPauseWasm)
	w.ok(w.list(slIssuer, "other", slOther))
	w.ok(w.decline(slDao, "other", slOther, "x"))
	w.queue(slOther, dexcontracts.TokenWasm)
	w.refused(w.approve(slDao, "other", slOther), "not approved")
	require.Equal(t, "x", w.ct.StateGet(slRouter, "lst-no-other-"+slOther))
}

// A token that is still to be made: the yes is to exactly what was asked for, and only the
// mover can use it.
func TestSelfListing_AskedForBeforeItIsMade(t *testing.T) {
	const mover, ask = "hive:he-mover", "hive:bob:3:1000000000:250000000:28:4:My coin: the best"
	const pend, yes, no = "lst-pend-newcoin-" + ask, "lst-yes-newcoin", "lst-no-newcoin-" + ask
	w := slSetup(t)
	w.ct.StateSet(slHeList, "mv", "he-mover")

	// Only in one's own name, only for a name that is free, only as one plain line.
	w.refused(w.list(slIssuer, "newcoin", ask), "only its owner can ask")
	w.refused(w.list("hive:bo", "newcoin", ask), "only its owner can ask")
	w.refused(w.list(mover, "newcoin", ask), "only its owner can ask")
	w.refused(w.list(slDao, "newcoin", ask), "only its owner can ask")
	for _, bad := range []string{ask + "|x", ask + "\u00e9", ask + strings.Repeat("x", 281-len(ask))} {
		w.refused(w.list(slBob, "newcoin", bad), "plain characters")
	}
	w.ok(w.list(slBob, "newcoin", ask+strings.Repeat("x", 280-len(ask))))
	w.refused(w.list(slBob, "New", ask), "lowercase")
	w.refused(w.list(slBob, "hive", ask), "already registered")
	w.ct.StateSet(slHeList, "r|leo", slIssuer)
	w.refused(w.list(slBob, "leo", ask), "reserved")
	w.ok(w.call(slDao, slRouter, "set_blocked_names", `{"names":["btc"],"blocked":true}`))
	w.refused(w.list(slBob, "btc", ask), "big-coin list")

	// Nobody but the DAO says yes, and a no or a take back needs a new ask.
	w.refused(w.approve(slDao, "newcoin", ask), "no pending listing")
	w.ok(w.list(slBob, "newcoin", ask))
	require.Equal(t, "1", w.ct.StateGet(slRouter, pend))
	require.Empty(t, w.ct.StateGet(slRouter, "asset-newcoin"))
	for _, who := range []string{slBob, slIssuer, mover} {
		w.refused(w.approve(who, "newcoin", ask), "contract owner")
	}
	w.refused(w.approve(slDao, "newcoin", strings.Replace(ask, ":3:", ":4:", 1)), "no pending listing")
	w.refused(w.decline(slIssuer, "newcoin", ask, "x"), "contract owner")
	w.refused(w.decline("hive:bo", "newcoin", ask, "x"), "contract owner")
	w.refused(w.decline(mover, "newcoin", ask, "x"), "contract owner")
	w.ok(w.decline(slBob, "newcoin", ask, "Taken back by its owner."))
	require.Equal(t, "Taken back by its owner.", w.ct.StateGet(slRouter, no))
	w.refused(w.approve(slDao, "newcoin", ask), "no pending listing") // its money is on the way back
	w.ok(w.list(slBob, "newcoin", ask))
	w.ok(w.decline(slDao, "newcoin", ask, "x"))
	w.refused(w.approve(slDao, "newcoin", ask), "no pending listing")

	// The rules at the time of the yes count.
	w.ok(w.list(slBob, "newcoin", ask))
	w.ok(w.call(slDao, slRouter, "set_blocked_names", `{"names":["newcoin"],"blocked":true}`))
	w.refused(w.approve(slDao, "newcoin", ask), "big-coin list")
	w.ok(w.call(slDao, slRouter, "set_blocked_names", `{"names":["newcoin"],"blocked":false}`))
	r := w.ok(w.approve(slDao, "newcoin", ask))
	t.Logf("VERDICT approve what is not made yet: %d RC, log %v", r.RcUsed, r.Logs)
	require.Equal(t, ask, w.ct.StateGet(slRouter, yes))
	require.Empty(t, w.ct.StateGet(slRouter, pend))

	// The name is held for it. Its owner cannot undo the yes: from here on it is being made.
	w.refused(w.approve(slDao, "newcoin", ask), "no pending listing")
	w.refused(w.decline(slBob, "newcoin", ask, "x"), "no pending listing")
	w.refused(w.list(slBob, "newcoin", ask), "already registered")
	w.refused(w.list(slIssuer, "newcoin", strings.Replace(ask, "bob", "issuer", 1)), "already registered")

	// Somebody else's token of that name waits like any other, also the asker's own.
	w.token(slOther, "NEWCOIN", dexcontracts.TokenNoPauseWasm)
	w.ok(w.list(slIssuer, "newcoin", slOther))
	require.Empty(t, w.ct.StateGet(slRouter, "asset-newcoin"))
	require.Equal(t, ask, w.ct.StateGet(slRouter, yes))

	// The mover's is live at once, and that uses the yes up.
	w.token(slToken, "NEWCOIN", dexcontracts.TokenNoPauseWasm)
	w.ok(w.call(slIssuer, slToken, "changeOwner", `{"newOwner":"`+mover+`"}`))
	w.refused(w.list(slIssuer, "newcoin", slToken), "only the token's owner")
	w.ok(w.list(mover, "newcoin", slToken))
	require.Contains(t, w.ct.StateGet(slRouter, "asset-newcoin"), slToken)
	require.Empty(t, w.ct.StateGet(slRouter, yes))
	w.refused(w.approve(slDao, "newcoin", slOther), "already registered")

	// Without a yes the mover's own token waits too.
	w.token(slSecond, "SECOND", dexcontracts.TokenNoPauseWasm)
	w.ok(w.call(slIssuer, slSecond, "changeOwner", `{"newOwner":"`+mover+`"}`))
	w.ok(w.list(mover, "second", slSecond))
	require.Empty(t, w.ct.StateGet(slRouter, "asset-second"))
}

func TestSelfListing_WholePathOfABrandNewToken(t *testing.T) {
	w := slSetup(t)
	w.token(slToken, "NEWCOIN", dexcontracts.TokenNoPauseWasm)

	r := w.ok(w.list(slIssuer, "newcoin", slToken))
	t.Logf("VERDICT list_token (pending): %d RC", r.RcUsed)
	require.Empty(t, w.ct.StateGet(slRouter, "asset-newcoin"), "a pending token must not hold the name")
	w.refused(w.swap(slBob, "hbd", "newcoin", "1000"), "no suitable pool")
	w.refused(w.listPool(slIssuer, "newcoin", slPool), "not a self-listed token")
	w.refused(w.approve(slIssuer, "newcoin", slToken), "contract owner")
	w.refused(w.approve(slDao, "newcoin", slOther), "no pending listing")
	r = w.ok(w.approve(slDao, "newcoin", slToken))
	t.Logf("VERDICT approve_listing: %d RC", r.RcUsed)
	require.Contains(t, w.ct.StateGet(slRouter, "asset-newcoin"), slToken)
	require.NotContains(t, w.ct.StateGet(slRouter, "tokens"), "newcoin", "open listing must not grow the joined list")
	w.refused(w.approve(slDao, "newcoin", slToken), "no pending listing")
	w.refused(w.list(slIssuer, "newcoin", slToken), "already registered")

	w.pool(slPool, "newcoin", slToken)
	r = w.ok(w.listPool(slIssuer, "newcoin", slPool))
	t.Logf("VERDICT list_pool: %d RC", r.RcUsed)
	require.Equal(t, slPool, w.ct.StateGet(slRouter, "pool-hbd-newcoin"))
	w.refused(w.listPool(slIssuer, "newcoin", slPool), "already registered")
	w.refused(w.swap(slBob, "hbd", "newcoin", "1000"), "zero reserves")

	w.ok(w.call(slIssuer, slToken, "approve", `{"spender":"contract:`+slRouter+`","amount":"900000000"}`))
	w.ct.Deposit(slIssuer, 5_000_000, ledger_db.Asset("hbd"))
	w.refused(w.deposit(slIssuer, "newcoin", "1000000", "1000000", ""), "needs min_lp_out")
	w.refused(w.deposit(slIssuer, "newcoin", "1000000", "1000000", "0"), "needs min_lp_out")
	w.refused(w.deposit(slIssuer, "newcoin", "1000000", "1000000", "1000001"), "slippage")
	r = w.ok(w.deposit(slIssuer, "newcoin", "1000000", "1000000", "1000000"))
	t.Logf("VERDICT first deposit: %d RC", r.RcUsed)

	w.ct.Deposit(slBob, 5_000_000, ledger_db.Asset("hbd"))
	w.ct.Deposit(slBob, 5_000_000, ledger_db.Asset("hive"))
	r = w.ok(w.swap(slBob, "hbd", "newcoin", "10000"))
	t.Logf("VERDICT hbd->newcoin: %d RC, %s", r.RcUsed, r.Ret)
	r = w.ok(w.swap(slBob, "hive", "newcoin", "10000"))
	t.Logf("VERDICT hive->newcoin (two hops): %d RC", r.RcUsed)
	w.ok(w.call(slBob, slToken, "approve", `{"spender":"contract:`+slRouter+`","amount":"900000000"}`))
	r = w.ok(w.swap(slBob, "newcoin", "hbd", "5000"))
	t.Logf("VERDICT newcoin->hbd: %d RC", r.RcUsed)
	r = w.ok(w.swap(slBob, "newcoin", "hive", "5000"))
	t.Logf("VERDICT newcoin->hive (two hops): %d RC", r.RcUsed)
	r = w.ok(w.swap(slBob, "hbd", "hive", "5000"))
	t.Logf("VERDICT hbd->hive (a DAO pool): %d RC", r.RcUsed)
	w.ok(w.withdraw(slIssuer, "newcoin", "1000000"))
}

func TestSelfListing_TokensThatAreRefused(t *testing.T) {
	good := dexcontracts.TokenNoPauseWasm
	cases := []struct {
		name string
		why  string
		run  func(w slWorld) *test_utils.ContractTestCallResult
	}{
		{"listing closed", "not open", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", good)
			w.ok(w.call(slDao, slRouter, "set_listing_open", `{"open":false}`))
			return w.list(slIssuer, "newcoin", slToken)
		}},
		{"no such contract", "not approved", func(w slWorld) *test_utils.ContractTestCallResult {
			return w.list(slIssuer, "newcoin", slOther)
		}},
		{"today's token build, with pause", "not approved", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", dexcontracts.TokenWasm)
			return w.list(slIssuer, "newcoin", slToken)
		}},
		{"other code first, then the approved build", "not approved", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", dexcontracts.TokenWasm)
			w.ct.IncrementBlocks(1)
			w.ct.RegisterContract(slToken, slIssuer, good)
			return w.list(slIssuer, "newcoin", slToken)
		}},
		{"other code queued", "not approved", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", good)
			w.queue(slToken, dexcontracts.TokenWasm)
			return w.list(slIssuer, "newcoin", slToken)
		}},
		{"build approval taken back", "not approved", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", good)
			w.ok(w.call(slDao, slRouter, "set_token_build", `{"build":"`+wasmBuild(w.t, good)+`","approved":false}`))
			return w.list(slIssuer, "newcoin", slToken)
		}},
		{"not initialized", "not initialized", func(w slWorld) *test_utils.ContractTestCallResult {
			w.ct.RegisterContract(slToken, slIssuer, good)
			return w.list(slIssuer, "newcoin", slToken)
		}},
		{"migration not finished", "migration is not finished", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", good)
			w.ct.StateSet(slToken, "mig", "run")
			return w.list(slIssuer, "newcoin", slToken)
		}},
		{"another name than the symbol", "symbol in lowercase", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", good)
			return w.list(slIssuer, "othercoin", slToken)
		}},
		{"a name with capitals", "lowercase ASCII", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", good)
			return w.list(slIssuer, "NEWCOIN", slToken)
		}},
		{"a symbol with a delimiter", "lowercase ASCII", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEW-COIN", good)
			return w.list(slIssuer, "new-coin", slToken)
		}},
		{"more than 18 decimals", "at most 18 decimals", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", good)
			w.ct.StateSet(slToken, "token_decimals", "\x13") // no approved build writes this
			return w.list(slIssuer, "newcoin", slToken)
		}},
		{"a symbol with a look-alike letter", "symbol in lowercase", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "\u212aAVA", good) // the Kelvin sign, which lowercases to a plain k
			return w.list(slIssuer, "kava", slToken)
		}},
		{"a stranger", "only the token's owner", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", good)
			return w.list(slBob, "newcoin", slToken)
		}},
		{"the owner's posting key", "active authority", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "NEWCOIN", good)
			self := *basicSelf(w.t, slIssuer)
			self.RequiredAuths, self.RequiredPostingAuths = []string{}, []string{slIssuer}
			r := w.ct.Call(state_engine.TxVscCallContract{Self: self, Caller: slIssuer, ContractId: slRouter, Action: "list_token",
				Payload: []byte(`{"name":"newcoin","contract":"` + slToken + `"}`), RcLimit: 5000})
			return &r
		}},
		{"a name that is taken", "already registered", func(w slWorld) *test_utils.ContractTestCallResult {
			w.token(slToken, "HIVE", good)
			return w.list(slIssuer, "hive", slToken)
		}},
		{"a big coin", "big-coin list", func(w slWorld) *test_utils.ContractTestCallResult {
			w.ok(w.call(slDao, slRouter, "set_blocked_names", `{"names":["dash","usdt"],"blocked":true}`))
			w.token(slToken, "DASH", good)
			return w.list(slIssuer, "dash", slToken)
		}},
		{"a Hive Engine name", "reserved for its Hive Engine token", func(w slWorld) *test_utils.ContractTestCallResult {
			w.ct.StateSet(slHeList, "r|leo", "leo.tokens")
			w.token(slToken, "LEO", good)
			return w.list(slIssuer, "leo", slToken)
		}},
		{"a Hive Engine name another contract took over", "reserved for its Hive Engine token", func(w slWorld) *test_utils.ContractTestCallResult {
			w.ct.StateSet(slHeList, "r|leo", "leo.tokens")
			w.ct.StateSet(slHeList, "f|leo", slOther)
			w.token(slToken, "LEO", good)
			return w.list(slIssuer, "leo", slToken)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := slSetup(t)
			w.refused(c.run(w), c.why)
			require.Empty(t, w.ct.StateGet(slRouter, "lst-tok-newcoin"))
		})
	}
}

func TestSelfListing_ApprovalChecksEverythingAgain(t *testing.T) {
	w := slSetup(t)
	w.token(slToken, "NEWCOIN", dexcontracts.TokenNoPauseWasm)
	w.ok(w.list(slIssuer, "newcoin", slToken))

	w.queue(slToken, dexcontracts.TokenWasm) // other code queued while the DAO looks
	w.refused(w.approve(slDao, "newcoin", slToken), "not approved")
	w.cancelQueued(slToken)

	w.ct.StateSet(slHeList, "r|newcoin", "someone") // the name gets reserved
	w.refused(w.approve(slDao, "newcoin", slToken), "reserved")
	w.ct.StateDelete(slHeList, "r|newcoin")

	// Two tokens ask for one name: the first approve wins, the other can never.
	w.token(slSecond, "NEWCOIN", dexcontracts.TokenNoPauseWasm)
	w.ok(w.list(slIssuer, "newcoin", slSecond))
	w.ok(w.approve(slDao, "newcoin", slSecond))
	w.refused(w.approve(slDao, "newcoin", slToken), "already registered")
	require.Contains(t, w.ct.StateGet(slRouter, "asset-newcoin"), slSecond)
}

func TestSelfListing_MigratedToken(t *testing.T) {
	w := slSetup(t)
	w.ct.StateSet(slHeList, "r|leo", slIssuer)
	w.ct.StateSet(slHeList, "f|leo", slToken)
	w.token(slToken, "LEO", dexcontracts.TokenNoPauseWasm)
	w.ct.StateSet(slToken, "mig", "live")
	w.ok(w.list(slIssuer, "leo", slToken))
	require.Contains(t, w.ct.StateGet(slRouter, "asset-leo"), slToken, "a finalized HE token is live at once")

	// The same token when its name is a big coin: it waits for the DAO.
	w = slSetup(t)
	w.ok(w.call(slDao, slRouter, "set_blocked_names", `{"names":["leo"],"blocked":true}`))
	w.ct.StateSet(slHeList, "r|leo", slIssuer)
	w.ct.StateSet(slHeList, "f|leo", slToken)
	w.token(slToken, "LEO", dexcontracts.TokenNoPauseWasm)
	w.ct.StateSet(slToken, "mig", "live")
	w.ok(w.list(slIssuer, "leo", slToken))
	require.Empty(t, w.ct.StateGet(slRouter, "asset-leo"))
	w.ok(w.approve(slDao, "leo", slToken))
	require.Contains(t, w.ct.StateGet(slRouter, "asset-leo"), slToken)
}

func TestSelfListing_PoolsThatAreRefused(t *testing.T) {
	initPool := func(w slWorld, id, payload string) {
		w.ct.RegisterContract(id, slIssuer, dexcontracts.DexWasm)
		w.ok(w.call(slIssuer, id, "init", payload))
	}
	base := `{"asset0":"hbd","asset1":"newcoin","asset1_mapping_contract":"` + slToken + `","fee_bps":8,"router_contract":"` + slRouter + `"`
	cases := []struct {
		name string
		why  string
		run  func(w slWorld) *test_utils.ContractTestCallResult
	}{
		{"a stranger's call", "only the token's owner", func(w slWorld) *test_utils.ContractTestCallResult {
			w.pool(slPool, "newcoin", slToken)
			return w.listPool(slBob, "newcoin", slPool)
		}},
		{"listing closed", "not open", func(w slWorld) *test_utils.ContractTestCallResult {
			w.pool(slPool, "newcoin", slToken)
			w.ok(w.call(slDao, slRouter, "set_listing_open", `{"open":false}`))
			return w.listPool(slIssuer, "newcoin", slPool)
		}},
		{"a DAO token", "not a self-listed token", func(w slWorld) *test_utils.ContractTestCallResult {
			return w.listPool(slIssuer, "hive", slHive)
		}},
		{"code that is no pool", "not approved", func(w slWorld) *test_utils.ContractTestCallResult {
			return w.listPool(slIssuer, "newcoin", slToken)
		}},
		{"other code first, then the pool build", "not approved", func(w slWorld) *test_utils.ContractTestCallResult {
			w.ct.RegisterContract(slPool, slIssuer, dexcontracts.TokenWasm)
			w.ct.IncrementBlocks(1)
			initPool(w, slPool, base+`}`)
			return w.listPool(slIssuer, "newcoin", slPool)
		}},
		{"not initialized", "not initialized", func(w slWorld) *test_utils.ContractTestCallResult {
			w.ct.RegisterContract(slPool, slIssuer, dexcontracts.DexWasm)
			return w.listPool(slIssuer, "newcoin", slPool)
		}},
		{"another pair", "must hold exactly", func(w slWorld) *test_utils.ContractTestCallResult {
			initPool(w, slPool, `{"asset0":"hive","asset1":"newcoin","asset1_mapping_contract":"`+slToken+`","fee_bps":8,"router_contract":"`+slRouter+`"}`)
			return w.listPool(slIssuer, "newcoin", slPool)
		}},
		{"another token contract", "another token contract", func(w slWorld) *test_utils.ContractTestCallResult {
			initPool(w, slPool, strings.Replace(base, slToken, slOther, 1)+`}`)
			return w.listPool(slIssuer, "newcoin", slPool)
		}},
		{"HBD through a contract", "another token contract", func(w slWorld) *test_utils.ContractTestCallResult {
			initPool(w, slPool, base+`,"asset0_mapping_contract":"`+slToken+`"}`)
			return w.listPool(slIssuer, "newcoin", slPool)
		}},
		{"another router", "another router", func(w slWorld) *test_utils.ContractTestCallResult {
			initPool(w, slPool, strings.Replace(base, slRouter, slOther, 1)+`}`)
			return w.listPool(slIssuer, "newcoin", slPool)
		}},
		{"a stable pool", "stable pool", func(w slWorld) *test_utils.ContractTestCallResult {
			initPool(w, slPool, base+`,"curve":"stable","amp":100,"decimals0":3,"decimals1":3}`)
			return w.listPool(slIssuer, "newcoin", slPool)
		}},
		{"a suspended token", "suspended", func(w slWorld) *test_utils.ContractTestCallResult {
			w.pool(slPool, "newcoin", slToken)
			w.ok(w.call(slDao, slRouter, "suspend_listing", `{"name":"newcoin","suspended":true}`))
			return w.listPool(slIssuer, "newcoin", slPool)
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := slSetup(t)
			w.token(slToken, "NEWCOIN", dexcontracts.TokenNoPauseWasm)
			w.ok(w.list(slIssuer, "newcoin", slToken))
			w.ok(w.approve(slDao, "newcoin", slToken))
			w.refused(c.run(w), c.why)
			require.Empty(t, w.ct.StateGet(slRouter, "pool-hbd-newcoin"))
		})
	}
}

// Whatever stops a listed token or pool stops swaps and deposits, both ways and
// through both hops, moves nothing, and never stops a withdrawal.
func TestSelfListing_WhatStopsAListedPoolNeverStopsAWithdrawal(t *testing.T) {
	stops := []struct {
		name, why  string
		stop, undo func(w slWorld)
	}{
		{"suspended", "suspended",
			func(w slWorld) {
				w.ok(w.call(slDao, slRouter, "suspend_listing", `{"name":"newcoin","suspended":true}`))
			},
			func(w slWorld) {
				w.ok(w.call(slDao, slRouter, "suspend_listing", `{"name":"newcoin","suspended":false}`))
			}},
		{"token code queued", "token contract " + slToken + " has code that is not approved",
			func(w slWorld) { w.queue(slToken, dexcontracts.TokenWasm) }, func(w slWorld) { w.cancelQueued(slToken) }},
		{"pool code queued", "pool contract " + slPool + " has code that is not approved",
			func(w slWorld) { w.queue(slPool, dexcontracts.TokenWasm) }, func(w slWorld) { w.cancelQueued(slPool) }},
		{"token build revoked", "token contract " + slToken + " has code that is not approved",
			func(w slWorld) {
				w.ok(w.call(slDao, slRouter, "set_token_build", `{"build":"`+wasmBuild(w.t, dexcontracts.TokenNoPauseWasm)+`","approved":false}`))
			},
			func(w slWorld) {
				w.ok(w.call(slDao, slRouter, "set_token_build", `{"build":"`+wasmBuild(w.t, dexcontracts.TokenNoPauseWasm)+`","approved":true}`))
			}},
	}
	for _, c := range stops {
		t.Run(c.name, func(t *testing.T) {
			w := slLive(t)
			w.ok(w.swap(slBob, "hbd", "newcoin", "10000"))
			w.ok(w.call(slBob, slToken, "approve", `{"spender":"contract:`+slRouter+`","amount":"900000000"}`))
			before := []any{slBalance(w, slBob), slBalance(w, "contract:"+slPool), w.ct.GetBalance("contract:"+slPool, "hbd")}
			c.stop(w)
			for _, s := range [][3]string{{"hbd", "newcoin", "1000"}, {"newcoin", "hbd", "1000"}, {"hive", "newcoin", "1000"}, {"newcoin", "hive", "1000"}} {
				w.refused(w.swap(slBob, s[0], s[1], s[2]), c.why)
			}
			w.refused(w.deposit(slIssuer, "newcoin", "1000", "1000", "1"), c.why)
			require.Equal(t, before, []any{slBalance(w, slBob), slBalance(w, "contract:"+slPool), w.ct.GetBalance("contract:"+slPool, "hbd")})
			w.ok(w.swap(slBob, "hbd", "hive", "1000")) // the DAO's pool does not care
			w.ok(w.withdraw(slIssuer, "newcoin", "400000"))
			c.undo(w)
			w.ok(w.swap(slBob, "hbd", "newcoin", "1000"))
			w.ok(w.swap(slBob, "newcoin", "hbd", "1000"))
		})
	}
}

// A swap that must complete or go back to Hive goes back when the pool is stopped.
func TestSelfListing_AStoppedPoolSendsAHiveSwapBack(t *testing.T) {
	w := slLive(t)
	w.ok(w.call(slDao, slRouter, "suspend_listing", `{"name":"newcoin","suspended":true}`))
	r := w.ok(w.call(slBob, slRouter, "execute", `{"type":"swap","version":"1.0.0","asset_in":"hbd","asset_out":"newcoin","amount_in":"10000","min_amount_out":"1","recipient":"`+slBob+`","return_address":{"chain":"HIVE","address":"bob"}}`, slAllow("hbd", "10.000")))
	require.Contains(t, r.Ret, `"refunded":"10000"`)
}

// A speck in an empty pool, then the first real deposit: with the guard the router
// asks for, the deposit fails whole instead of being trimmed to the speck's price.
func TestSelfListing_ASpeckInAnEmptyPoolCannotTakeTheFirstDeposit(t *testing.T) {
	w := slSetup(t)
	w.token(slToken, "NEWCOIN", dexcontracts.TokenNoPauseWasm)
	w.ok(w.list(slIssuer, "newcoin", slToken))
	w.ok(w.approve(slDao, "newcoin", slToken))
	w.pool(slPool, "newcoin", slToken)
	w.ok(w.listPool(slIssuer, "newcoin", slPool))
	w.ok(w.call(slIssuer, slToken, "transfer", `{"to":"`+slBob+`","amount":"2000000"}`))
	w.ok(w.call(slBob, slToken, "approve", `{"spender":"contract:`+slPool+`","amount":"2000000"}`))
	w.ok(w.call(slBob, slPool, "add_liquidity", `{"amount0":"1","amount1":"1000000","recipient":"`+slBob+`"}`, slAllow("hbd", "1.000")))

	w.ok(w.call(slIssuer, slToken, "approve", `{"spender":"contract:`+slRouter+`","amount":"900000000"}`))
	w.ct.Deposit(slIssuer, 5_000_000, ledger_db.Asset("hbd"))
	before := w.ct.GetBalance("contract:"+slPool, "hbd")
	w.refused(w.deposit(slIssuer, "newcoin", "1000000", "1000000", "1000000"), "slippage")
	require.Equal(t, before, w.ct.GetBalance("contract:"+slPool, "hbd"))
}

func TestSelfListing_OnlyTheDaoSetsTheRules(t *testing.T) {
	w := slSetup(t)
	calls := map[string]string{
		"set_token_build":   `{"build":"` + wasmBuild(t, dexcontracts.TokenWasm) + `","approved":true}`,
		"set_blocked_names": `{"names":["leo"],"blocked":true}`,
		"set_he_list":       `{"contract":"` + slToken + `"}`,
		"set_listing_open":  `{"open":false}`,
		"approve_listing":   `{"name":"newcoin","contract":"` + slToken + `"}`,
		"decline_listing":   `{"name":"newcoin","contract":"` + slToken + `","reason":"no"}`,
		"suspend_listing":   `{"name":"newcoin","suspended":true}`,
	}
	for action, payload := range calls {
		w.refused(w.call(slBob, slRouter, action, payload), "contract owner")
		self := *basicSelf(t, slDao) // the DAO's posting key
		self.RequiredAuths, self.RequiredPostingAuths = []string{}, []string{slDao}
		r := w.ct.Call(state_engine.TxVscCallContract{Self: self, Caller: slDao, ContractId: slRouter, Action: action, Payload: []byte(payload), RcLimit: 5000})
		w.refused(&r, "active authority")
	}
	w.refused(w.call(slDao, slRouter, "set_he_list", `{"contract":"`+slHive+`"}`), "already set")
	w.refused(w.call(slDao, slRouter, "set_token_build", `{"build":"bafkreitoken","approved":true}`), "go:bafk")
	w.refused(w.call(slDao, slRouter, "set_blocked_names", `{"names":["a,b"],"blocked":true}`), "not a token name")
	w.refused(w.call(slDao, slRouter, "suspend_listing", `{"name":"hive","suspended":true}`), "not a self-listed token")
	names := make([]string, 201)
	for i := range names {
		names[i] = fmt.Sprintf(`"n%d"`, i)
	}
	w.refused(w.call(slDao, slRouter, "set_blocked_names", `{"names":[],"blocked":true}`), "1 to 200 names per call")
	w.refused(w.call(slDao, slRouter, "set_blocked_names", `{"names":[`+strings.Join(names, ",")+`],"blocked":true}`), "1 to 200 names per call")
	w.ok(w.call(slDao, slRouter, "set_blocked_names", `{"names":[`+strings.Join(names[:200], ",")+`],"blocked":true}`))
}

// Before the HE list is set nobody can open listing: reserved names could not be told.
func TestSelfListing_CannotOpenWithoutTheHeList(t *testing.T) {
	ct := test_utils.NewContractTest()
	t.Cleanup(func() { ct.DataLayer.Stop() })
	ct.Version = consensusversion.V0_21_0
	w := slWorld{t, &ct}
	ct.RegisterContract(slRouter, slDao, dexcontracts.DexRouterV2Wasm)
	w.ok(w.call(slDao, slRouter, "init", ""))
	w.refused(w.call(slDao, slRouter, "set_listing_open", `{"open":true}`), "HE list contract first")
	w.refused(w.call(slDao, slRouter, "set_he_list", `{"contract":"`+slOther+`"}`), "not a contract")
}

// What the checks cost a swap: the same token and pool, once self-listed and once
// registered by the DAO, give the same amounts; only the RC differs.
func TestSelfListing_SameAmountsAsADaoPool(t *testing.T) {
	type got struct{ out, in string }
	run := func(dao bool) (g got, rc [4]int64) {
		w := slSetup(t)
		w.token(slToken, "NEWCOIN", dexcontracts.TokenNoPauseWasm)
		w.pool(slPool, "newcoin", slToken)
		if dao {
			w.ok(w.call(slDao, slRouter, "register_token", `{"name":"newcoin","chain":"MAGI","mapping_contract":"`+slToken+`"}`))
			w.ok(w.call(slDao, slRouter, "register_pool", `{"asset0":"hbd","asset1":"newcoin","dex_contract_id":"`+slPool+`"}`))
		} else {
			w.ok(w.list(slIssuer, "newcoin", slToken))
			w.ok(w.approve(slDao, "newcoin", slToken))
			w.ok(w.listPool(slIssuer, "newcoin", slPool))
		}
		w.ok(w.call(slIssuer, slToken, "approve", `{"spender":"contract:`+slRouter+`","amount":"900000000"}`))
		w.ct.Deposit(slIssuer, 5_000_000, ledger_db.Asset("hbd"))
		w.ct.Deposit(slBob, 5_000_000, ledger_db.Asset("hbd"))
		d := w.ok(w.deposit(slIssuer, "newcoin", "1000000", "1000000", "1000000"))
		a := w.ok(w.swap(slBob, "hbd", "newcoin", "10000"))
		w.ok(w.call(slBob, slToken, "approve", `{"spender":"contract:`+slRouter+`","amount":"900000000"}`))
		b := w.ok(w.swap(slBob, "newcoin", "hbd", "5000"))
		c := w.ok(w.swap(slBob, "newcoin", "hive", "1000"))
		return got{a.Ret, b.Ret + c.Ret}, [4]int64{d.RcUsed, a.RcUsed, b.RcUsed, c.RcUsed}
	}
	self, selfRc := run(false)
	dao, daoRc := run(true)
	require.Equal(t, dao, self)
	t.Logf("VERDICT RC (deposit, hbd->token, token->hbd, token->hive): self-listed %v, DAO-registered %v", selfRc, daoRc)
}
