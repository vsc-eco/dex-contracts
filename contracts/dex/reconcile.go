package main

import (
	"math/big"

	ce "github.com/vsc-eco/dex-contracts/contracterrors"
	"github.com/vsc-eco/dex-contracts/contracts/types"
	"github.com/vsc-eco/dex-contracts/sdk"
)

// reconcileReservesToHoldings is migration v5 (DAO-POOL-BOOKS-DEFICIT-1).
//
// Pool code before DX-H1 (20ba71b, 2026-06-08) booked the network credit to the
// system fee AND left it in the output reserve; claim_fees then paid it out, so
// the reserve kept counting tokens that had left. The two DAO pools ran that
// code from 04-01 and still carry it (mainnet 12-08: hive_hbd short 1.392 HBD
// and 40.132 HIVE, btc_hbd short 4.646 HBD and 6,527 sats), so the last LP out
// would be short. The double count sits in the reserve, so the reserve is what
// is corrected: books come down to what is held, never up. THORChain did the
// same for phantom credit on two ETH vaults (store migration 14->15,
// fixVaultClamps_v3_18_0: a one-off ledger correction, no coins move) and its
// solvency check measures books against holdings (insolvencyCheck); Chainflip
// pays a liability only up to what is available (cf-asset-balances reconcile).
//
// Once and with no input: a reserve drops to (holding - system fee) when the
// pool holds less than reserve + fee. It never raises a reserve or touches a
// fee. A gap above 1% of the reserve is refused as a misread, not this residue.
// A mapped asset is read only where its balance layout is known (the BTC
// mapping's "a-{account}", compact big-endian); other mapped sides are left as
// they are (no pool on them carries the residue).
func reconcileReservesToHoldings() {
	self := sdk.GetEnvKey("contract.id")
	if self == nil || *self == "" {
		ce.CustomAbort(ce.NewContractError(ce.ErrStateAccess, "migrate v5: no contract id"))
	}
	account := "contract:" + *self
	sides := [2]struct{ name, mapping, reserveKey, feeKey string }{
		{getStr(types.KeyAsset0Name), getStr(types.KeyAsset0Mapping), types.KeyReserve0, types.KeySystemFee0},
		{getStr(types.KeyAsset1Name), getStr(types.KeyAsset1Mapping), types.KeyReserve1, types.KeySystemFee1},
	}
	for _, s := range sides {
		held, readable := poolHolding(account, s.name, s.mapping)
		if !readable {
			sdk.Log("reconcile|a=" + s.name + "|skip=unreadable")
			continue
		}
		reserve := getBigInt(s.reserveKey)
		fee := getBigInt(s.feeKey)
		if held.Cmp(new(big.Int).Add(reserve, fee)) >= 0 {
			continue
		}
		want := new(big.Int).Sub(held, fee)
		if want.Sign() < 0 {
			ce.CustomAbort(ce.NewContractError(ce.ErrStateAccess, "migrate v5: "+s.name+" holding is below its system fee"))
		}
		gap := new(big.Int).Sub(reserve, want)
		if new(big.Int).Mul(gap, big.NewInt(100)).Cmp(reserve) > 0 {
			ce.CustomAbort(ce.NewContractError(ce.ErrStateAccess, "migrate v5: "+s.name+" gap "+gap.String()+
				" is above 1% of the reserve "+reserve.String()+": refusing"))
		}
		setBigInt(s.reserveKey, want)
		sdk.Log("reconcile|a=" + s.name + "|r=" + reserve.String() + ">" + want.String() +
			"|held=" + held.String() + "|f=" + fee.String())
	}
}

// poolHolding is what the pool's own account holds of an asset: the ledger for
// a native asset, the BTC mapping's balance record for "btc".
func poolHolding(account, name, mapping string) (*big.Int, bool) {
	if mapping == "" {
		return big.NewInt(sdk.GetBalance(sdk.Address(account), sdk.Asset(name))), true
	}
	if name != "btc" {
		return nil, false
	}
	raw := sdk.ContractStateGet(mapping, "a-"+account)
	if raw == nil || *raw == "" {
		return new(big.Int), true // the mapping deletes a zero balance
	}
	if len(*raw) > 8 {
		return nil, false
	}
	return new(big.Int).SetBytes([]byte(*raw)), true
}
