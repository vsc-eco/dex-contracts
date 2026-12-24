# Self-listing

A token's owner can list the token and its HBD pool. No node release is needed, and for the pool nobody has to approve anything. It needs Magi consensus 0.21.0 (`contracts.info`): below it a router with this code does not start, so update the router only after 0.21.0 is active.

## Why it is safe to route through a stranger's contract

The router does not trust the contract. It trusts its code, over its whole life. An owner can deploy bad code, let it write any balance, and then update to good code. So the router asks the node for every build a contract ever had or has queued, and takes the contract only if all of them are approved:

- token builds: the router's own list (`set_token_build`), written the way `contracts.info` writes them, `go:bafk...`;
- pool builds: the list in the node (`PendulumPoolBuilds`).

It asks again on every swap and deposit. An update waits 48 hours before it runs, so the moment an owner queues other code, swaps and deposits stop and the liquidity providers still have those 48 hours to leave. Withdrawals are never checked.

Tokens and pools registered with `register_token` and `register_pool` go through none of this, and cost what they cost before. A swap through a self-listed pool costs about 190 RC more per pool.

## The steps for a token's owner

All of them with the **active** key, from the account that owns the token.

1. Deploy the approved token build and call its `init`. The name on Magi is the symbol in lowercase, only letters `a-z` and digits.
2. `list_token` `{"name":"newcoin","contract":"vsc1..."}`
   - a token that migrated from Hive Engine goes live at once;
   - any other token waits for the router's owner. It holds no name while it waits: another token can ask for the same one. A no comes with a reason, in the state key `lst-no-{name}-{contract}`. The token's owner can call `list_token` again.
3. Deploy the approved pool build, unchanged, and call its `init` with exactly `hbd` and the token, the token's contract as its mapping contract, and this router as `router_contract`.
4. `list_pool` `{"token":"newcoin","pool":"vsc1..."}`. The pool may be empty.
5. `execute` with a `deposit`. For a self-listed pool `min_lp_out` must be there and above 0: anyone can be first in an empty pool, and a deposit without it is cut down to whatever price is in there.

What `list_token` refuses: a name that is taken, a name on the big-coin list (`dash`, `usdt`, ...), a name reserved for a Hive Engine token by any contract but the one that took it over, a token that is not initialized or whose migration is not finished.

What `list_pool` refuses: a pool with other assets, another token contract or another router, a stable pool, and a second pool for the same pair.

## What the router's owner does

| Method | Payload | |
|---|---|---|
| `set_token_build` | `{"build":"go:bafk...","approved":true}` | approve a token build, or take it back. Taking it back stops swaps and deposits of every token that ever ran it |
| `set_he_list` | `{"contract":"vsc1..."}` | the Hive Engine list contract. Once, for good |
| `set_blocked_names` | `{"names":["dash","usdt"],"blocked":true}` | the big-coin list, up to 200 names a call |
| `set_listing_open` | `{"open":true}` | open or close `list_token` and `list_pool`. Does not touch what is listed |
| `approve_listing` | `{"name":"newcoin","contract":"vsc1..."}` | the yes to a waiting or a declined token. It checks everything again |
| `decline_listing` | `{"name":"newcoin","contract":"vsc1...","reason":"..."}` | the no to a waiting token. The reason is public, 1 to 280 plain characters without a vertical bar. The owner can ask again |
| `suspend_listing` | `{"name":"newcoin","suspended":true}` | stop swaps and deposits of one self-listed token, or let them run again. Withdrawals go on |

All need the owner's active key and cannot be called through a contract.

## Logs

`lst_pend|n=|c=|by=`, `lst_live|n=|c=`, `lst_no|n=|c=|why=`, `lst_susp|n=|on=`, `lst_build|b=|ok=`, `lst_block|n=|on=`, `lst_he|c=`, `lst_open|on=`, and `reg_pool|a0=|a1=|pool=` for a pool, the same line `register_pool` writes.

Self-listed tokens are not in the comma-joined token list of the router. Read them from these logs.
