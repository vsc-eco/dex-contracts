package tests

// DAO-POOL-BOOKS-DEFICIT-1 (row 34): the two DAO pools ran pre-DX-H1 code that
// kept the network credit in the reserve after booking it to the system fee, and
// claim_fees paid it out. Their reserves still count tokens that left (mainnet
// 12-08), so the last LP out or the final fee claim is short. Migration v5 sets
// each reserve to (holding - system fee) once, with no input.

import (
	"math/big"
	"strings"
	"testing"

	"vsc-node/lib/test_utils"
	"vsc-node/modules/db/vsc/contracts"
	ledger_db "vsc-node/modules/db/vsc/ledger"
	state_engine "vsc-node/modules/state-processing"

	"github.com/CosmWasm/tinyjson"
	"github.com/stretchr/testify/require"

	dexcontracts "github.com/vsc-eco/dex-contracts"
	"github.com/vsc-eco/dex-contracts/contracts/types"
)

const r34Owner = "hive:milo-hpr"

func bigBytes(n int64) string { return string(big.NewInt(n).Bytes()) }

func r34Migrate(t *testing.T, ct *test_utils.ContractTest, dexId, caller string) (bool, string, string) {
	t.Helper()
	r := ct.Call(state_engine.TxVscCallContract{
		Self: *basicSelf(t, caller), ContractId: dexId, Action: "migrate", Payload: []byte(""),
		RcLimit: 2000, Intents: []contracts.Intent{}, Caller: caller,
	})
	var logs []string
	for _, l := range r.Logs {
		logs = append(logs, l.Logs...)
	}
	return r.Success, r.Ret + r.ErrMsg, strings.Join(logs, "\n")
}

// daoShapedNativePool is a hbd/hive pool as the live DAO pool stands: migration
// version 4, system fees owed, and reserves that count `gap` more than it holds.
func daoShapedNativePool(t *testing.T, f0, gap0, f1, gap1 int64) (*test_utils.ContractTest, string) {
	ct, _, dexId := setupNativeHiveHbdPool(t, 10_000_000, 10_000_000)
	acct := "contract:" + dexId
	hbd := ct.GetBalance(acct, ledger_db.Asset("hbd"))
	hive := ct.GetBalance(acct, ledger_db.Asset("hive"))
	ct.StateSet(dexId, types.KeyMigrateVer, "4")
	ct.StateSet(dexId, types.KeySystemFee0, bigBytes(f0))
	ct.StateSet(dexId, types.KeySystemFee1, bigBytes(f1))
	ct.StateSet(dexId, types.KeyReserve0, bigBytes(hbd-f0+gap0))
	ct.StateSet(dexId, types.KeyReserve1, bigBytes(hive-f1+gap1))
	return &ct, dexId
}

func TestRow34_V5SetsReservesToHoldings(t *testing.T) {
	// hive_hbd on mainnet 12-08: f0 10,774 HBD-units, 1,392 over; f1 306,104 HIVE-units, 40,132 over.
	ct, dexId := daoShapedNativePool(t, 10_774, 1_392, 306_104, 40_132)
	acct := "contract:" + dexId

	ok, ret, logs := r34Migrate(t, ct, dexId, "hive:someone-else")
	require.False(t, ok, "migrate is owner only")

	ok, ret, logs = r34Migrate(t, ct, dexId, r34Owner)
	require.True(t, ok, "migrate: %s", ret)
	t.Log(logs)
	require.Equal(t, "5", ct.StateGet(dexId, types.KeyMigrateVer))
	for i, asset := range []string{"hbd", "hive"} {
		rKey, fKey := types.KeyReserve0, types.KeySystemFee0
		if i == 1 {
			rKey, fKey = types.KeyReserve1, types.KeySystemFee1
		}
		held := big.NewInt(ct.GetBalance(acct, ledger_db.Asset(asset)))
		r := stateBigInt(ct, dexId, rKey)
		f := stateBigInt(ct, dexId, fKey)
		require.Zero(t, held.Cmp(new(big.Int).Add(r, f)), "%s: holding %s == reserve %s + fee %s", asset, held, r, f)
	}
	require.Equal(t, int64(10_774), stateBigInt(ct, dexId, types.KeySystemFee0).Int64(), "the fee is never touched")
	require.Contains(t, logs, "reconcile|a=hbd|")

	// Once: a second call changes nothing.
	r0 := ct.StateGet(dexId, types.KeyReserve0)
	ct.StateSet(dexId, types.KeyReserve0, bigBytes(stateBigInt(ct, dexId, types.KeyReserve0).Int64()+500))
	ok, ret, _ = r34Migrate(t, ct, dexId, r34Owner)
	require.True(t, ok, ret)
	require.NotEqual(t, r0, ct.StateGet(dexId, types.KeyReserve0), "v5 does not run twice")
}

// The damage: with the residue, the last LP out leaves too little for the fee
// claim. After v5 both are paid in full and the pool ends empty.
func TestRow34_LastLpAndFeeClaimPaidAfterV5(t *testing.T) {
	ct, dexId := daoShapedNativePool(t, 10_774, 1_392, 306_104, 40_132)
	ok, ret, _ := r34Migrate(t, ct, dexId, r34Owner)
	require.True(t, ok, ret)

	lp := stateBigInt(ct, dexId, types.KeyLpPrefix+r34Owner)
	payload, _ := tinyjson.Marshal(types.RemoveLiquidityParams{LpAmount: lp.String(), Recipient: r34Owner})
	rr := ct.Call(state_engine.TxVscCallContract{
		Self: *basicSelf(t, r34Owner), ContractId: dexId, Action: "remove_liquidity", Payload: payload,
		RcLimit: 2000, Intents: []contracts.Intent{}, Caller: r34Owner,
	})
	require.True(t, rr.Success, "last LP out: %s %s", rr.Err, rr.ErrMsg)
	cr := ct.Call(state_engine.TxVscCallContract{
		Self: *basicSelf(t, r34Owner), ContractId: dexId, Action: "claim_fees", Payload: []byte("{}"),
		RcLimit: 2000, Intents: []contracts.Intent{}, Caller: r34Owner,
	})
	require.True(t, cr.Success, "final fee claim: %s %s", cr.Err, cr.ErrMsg)
	acct := "contract:" + dexId
	t.Logf("left in the pool: hbd %d hive %d", ct.GetBalance(acct, "hbd"), ct.GetBalance(acct, "hive"))
}

// btc_hbd on mainnet 12-08: BTC on the mapping (2,363,094 sats held, r0 2,349,826,
// f0 19,795: 6,527 over), HBD native (20,594 fee, 4,646 over).
func TestRow34_BtcSideReadFromTheMapping(t *testing.T) {
	ct, dexId := daoShapedNativePool(t, 0, 0, 20_594, 4_646)
	mapping := "vsc1BtcMappingForRow34TestXXXXXXXXXXXX"
	ct.RegisterContract(mapping, r34Owner, dexcontracts.DexWasm) // only its state is read
	// side 0 becomes the mapped BTC, side 1 the native HBD
	ct.StateSet(dexId, types.KeyAsset0Name, "btc")
	ct.StateSet(dexId, types.KeyAsset0Mapping, mapping)
	ct.StateSet(dexId, types.KeyAsset1Name, "hbd")
	acct := "contract:" + dexId
	hbd := ct.GetBalance(acct, ledger_db.Asset("hbd"))
	ct.StateSet(dexId, types.KeyReserve1, bigBytes(hbd-20_594+4_646))
	ct.StateSet(mapping, "a-"+acct, bigBytes(2_363_094)) // the BTC mapping's compact big-endian balance
	ct.StateSet(dexId, types.KeyReserve0, bigBytes(2_349_826))
	ct.StateSet(dexId, types.KeySystemFee0, bigBytes(19_795))

	ok, ret, logs := r34Migrate(t, ct, dexId, r34Owner)
	require.True(t, ok, ret)
	t.Log(logs)
	require.Equal(t, int64(2_363_094-19_795), stateBigInt(ct, dexId, types.KeyReserve0).Int64())
	require.Equal(t, hbd-20_594, stateBigInt(ct, dexId, types.KeyReserve1).Int64())
}

func TestRow34_Guards(t *testing.T) {
	t.Run("a gap above 1% of the reserve is refused and nothing moves", func(t *testing.T) {
		ct, dexId := daoShapedNativePool(t, 0, 200_000, 0, 0) // 2%
		r0 := ct.StateGet(dexId, types.KeyReserve0)
		ok, ret, _ := r34Migrate(t, ct, dexId, r34Owner)
		require.False(t, ok, ret)
		require.Equal(t, r0, ct.StateGet(dexId, types.KeyReserve0))
		require.Equal(t, "4", ct.StateGet(dexId, types.KeyMigrateVer))
	})
	t.Run("a refusal on the second side leaves the first side unwritten", func(t *testing.T) {
		ct, dexId := daoShapedNativePool(t, 0, 1_000, 0, 200_000) // hbd 0.01% (would be written), hive 2%
		r0, r1 := ct.StateGet(dexId, types.KeyReserve0), ct.StateGet(dexId, types.KeyReserve1)
		ok, ret, _ := r34Migrate(t, ct, dexId, r34Owner)
		require.False(t, ok, ret)
		require.Equal(t, r0, ct.StateGet(dexId, types.KeyReserve0), "the whole call reverts")
		require.Equal(t, r1, ct.StateGet(dexId, types.KeyReserve1))
		require.Equal(t, "4", ct.StateGet(dexId, types.KeyMigrateVer))
	})
	t.Run("a missing BTC balance record is refused", func(t *testing.T) {
		ct, dexId := daoShapedNativePool(t, 0, 0, 0, 0)
		mapping := "vsc1BtcMappingForRow34TestXXXXXXXXXXXX"
		ct.RegisterContract(mapping, r34Owner, dexcontracts.DexWasm)
		ct.StateSet(dexId, types.KeyAsset0Name, "btc")
		ct.StateSet(dexId, types.KeyAsset0Mapping, mapping)
		ok, ret, _ := r34Migrate(t, ct, dexId, r34Owner)
		require.False(t, ok, ret)
	})
	t.Run("a surplus is never raised", func(t *testing.T) {
		ct, dexId := daoShapedNativePool(t, 1_000, -5_000, 0, 0) // holds 5,000 more than its books
		r0 := ct.StateGet(dexId, types.KeyReserve0)
		ok, ret, _ := r34Migrate(t, ct, dexId, r34Owner)
		require.True(t, ok, ret)
		require.Equal(t, r0, ct.StateGet(dexId, types.KeyReserve0))
	})
	t.Run("another mapped asset is left as it is", func(t *testing.T) {
		ct, dexId := daoShapedNativePool(t, 0, 0, 0, 40_000)
		ct.StateSet(dexId, types.KeyAsset0Name, "usdc")
		ct.StateSet(dexId, types.KeyAsset0Mapping, "vsc1EvmMappingForRow34TestXXXXXXXXXXXX")
		r0 := ct.StateGet(dexId, types.KeyReserve0)
		ok, ret, logs := r34Migrate(t, ct, dexId, r34Owner)
		require.True(t, ok, ret)
		require.Equal(t, r0, ct.StateGet(dexId, types.KeyReserve0))
		require.Contains(t, logs, "reconcile|a=usdc|skip=unreadable")
		require.Contains(t, logs, "reconcile|a=hive|")
	})
}

// A pool made with this code has no residue: it starts at v5, so migrate never
// runs the reconcile on it.
func TestRow34_NewPoolStartsAtV5(t *testing.T) {
	ct, _, dexId := setupNativeHiveHbdPool(t, 10_000_000, 10_000_000)
	require.Equal(t, "5", ct.StateGet(dexId, types.KeyMigrateVer))
	ct.StateSet(dexId, types.KeyReserve0, bigBytes(stateBigInt(&ct, dexId, types.KeyReserve0).Int64()+100))
	r0 := ct.StateGet(dexId, types.KeyReserve0)
	ok, ret, logs := r34Migrate(t, &ct, dexId, r34Owner)
	require.True(t, ok, ret)
	require.Equal(t, r0, ct.StateGet(dexId, types.KeyReserve0))
	require.NotContains(t, logs, "reconcile|")
}
