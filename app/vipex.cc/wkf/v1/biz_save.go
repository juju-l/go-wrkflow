package v1

// BizSaveFunc 在实例派发前产出「一条业务写入语句」。
//
// 引擎传给 in 的内容固定为两项：
//   - in["vars"]：调用 Run 时传入的规则参数（浅拷贝，改动不影响实例 Vars）；
//   - in["instanceId"]：引擎刚生成的实例 ID。
//
// 返回的 sql 交给 BizStore.Run 执行一次，args 按 $1..$n 顺序绑定。
// 回调同步执行在 Run 的调用方 goroutine 上，必须快速返回；失败时 Run 直接
// 返回错误且不创建实例，因此不会出现「实例在跑、业务行没写」的中间态。
type BizSaveFunc func(in map[string]any) (sql string, args []any, err error)
