# 依賴探針記錄

日期：2026-12-07。平台：darwin/arm64；GUI 實測環境為 darwin/arm64、1920x1080、scale 1、go1.27.3。
範圍：規格依賴的第三方模組，其真實版本、匯出符號與可編譯性。2026-12-08 起 `cmd/sideeye` 已實際連結 mygo、mygoui（經 `internal/gui`）與 `modernc.org/sqlite`（經 `internal/audit`、`internal/ledger`），第 4 節的數字已照現況更新，探針與 Spike 的歷史結果保留。

驗證程度請照字面讀：符號與編譯已驗證。執行期行為（透明、穿透、記憶體、FPS、Panel 焦點）已在 GUI 實測環境完成，結果與維護者決議見 7.5；Windows 11 尚未實測。

## 1. 版本

| 模組 | `@latest` | 發布日 | `go` 指令 |
|---|---|---|---|
| `github.com/egoist/mygo` | v0.11.1 | 2026-12-02 | 1.27.3 |
| `github.com/Cyenoch/mygoui` | v0.3.1 | 2026-11-14 | 1.27.3 |
| `modernc.org/sqlite` | v1.64.0 | 2026-12-01 | 1.26.0 |

mygo 另有 `v1.0.0-beta.1` 至 `beta.4` 預發行版，`@latest` 不會選到。mygoui 的 `go.mod` 宣告 mygo v0.9.0，Go 的最小版本選擇會取 v0.11.1。兩者都還在 0.x，API 可能變動，`go.mod` 已固定版本。

## 2. Go 工具鏈

| 項目 | 值 |
|---|---|
| 系統安裝的 `go version` | `go1.26.4 darwin/arm64` |
| 專案實際使用 | `go1.27.3 darwin/arm64` |

mygo 與 mygoui 要求 `go 1.27.3`，系統 Go 1.26.4 在 `GOTOOLCHAIN=auto`（預設）下自動下載並切換到 1.27.3。結果：

- `go.mod` 必須寫 `go 1.27.3`，其他機器與 CI 也要允許自動切換工具鏈或預先安裝 1.27.3。
- 在專案目錄內執行 `go version` 顯示 1.27.3，在其他目錄顯示 1.26.4，不要被這個差異誤導。

## 3. 規格假設與真實符號

全部在 `github.com/egoist/mygo@v0.11.1`，行號為模組快取內原始碼。

| 規格要的能力 | 真實符號 | 位置 |
|---|---|---|
| 透明 | `WindowOptions.Transparent bool` | `window.go:170` |
| 無框 | `WindowOptions.Frameless bool` | `window.go:121` |
| 置頂 | `WindowOptions.AlwaysOnTop bool`、`(*Window).SetAlwaysOnTop(bool)` | `window.go:158`、`:1398` |
| 不進工作列 | `WindowOptions.SkipTaskbar bool`（Linux 與 Windows 有效） | `window.go:163` |
| 去陰影 | `WindowOptions.DisableShadow bool` | `window.go:157` |
| 整窗穿透 | `WindowOptions.IgnoreMouseEvents bool`、`(*Window).SetIgnoreMouseEvents(bool)` | `window.go:213`、`:1434` |
| 局部輸入區域 | `(*Window).SetInputRegion([]mygo.Rectangle)`，`Rectangle{X, Y, Width, Height int}` | `window.go:1466`、`:60` |
| 不啟用 app 的浮動窗（顯示或聚焦時仍取得鍵盤，見 `SPEC.md` 2.3） | `WindowOptions.Panel bool` | `window.go:238` |
| 拖曳視窗 | `ui.Element.DragWindow()`（原生 UI 用；`--app-region: drag` 是網頁用） | `ui/api_gen.go:5030` |
| 繪製圖片 | `ui.Image(c, src ImageSource)`；`ImageSource` 可為 `*ui.Bitmap`、`*ui.SVG`、`*native.Texture` | `ui/api_gen.go:1715`、`ui/widgets.go:547` |
| 解碼圖片 | `ui.DecodeBitmap([]byte)`、`ui.DecodeImage([]byte)`、`ui.ParseSVG([]byte)` | `ui/bitmap.go:128`、`ui/svg.go:58` |
| 彈簧 | `Element.Spring(key, target, ...SpringOptions)`，`SpringOptions{Duration, Bounce}` 或 `{Mass, Stiffness, Damping}`（兩組不可混用，混用會 panic） | `ui/api_gen.go:8468`、`ui/motion.go:55` |
| 補間 | `Element.Animate`、`AnimateWith(..., Easing)`、`Keyframes` | `ui/api_gen.go:3686`、`:3775`、`:6156` |
| 要求下一幀 | `(*ui.Context).AnimationFrame()` | `ui/api_gen.go:327` |
| 窗內穿透 | `Element.PassThrough()`（只讓指標穿過元素到窗內其他內容，不會穿到桌面） | `ui/api_gen.go:7142` |
| 減少動態設定 | `ThemePreferences.ReduceMotion bool` | `modules.go:415` |

規格用語與真實名稱的差異：

- 規格寫的 `IgnoreMouseEvents / SetInputRegion` 都存在，名稱與預期一致。沒有名稱不符的情況。
- 規格寫「單視窗動態改 `SetInputRegion` 在 Windows 11 與 macOS 會有 DWM 殘影」，這一點與 mygo 文件相左，見第 5 節。
- mygoui 是元件庫，不提供視窗 API。Detail Card 必須是 `mygo.NewWindow` 加 mygoui 內容。

## 4. 編譯驗證

專案根目錄，`CGO_ENABLED=0`：

| 命令 | 結果 |
|---|---|
| `go build ./...` | 通過 |
| `go vet ./...` | 通過 |
| `go test ./...` | 通過 |
| `GOOS=windows GOARCH=amd64 go build ./cmd/sideeye` | 通過 |
| `GOOS=windows GOARCH=amd64 go build ./...`（含 mygo、mygoui、sqlite 探針） | 通過 |
| `GOOS=linux GOARCH=amd64 go build ./...` | 通過 |
| `GOOS=darwin GOARCH=arm64 go build ./...` | 通過 |

`scripts/cross-build.sh` 重現上面三個平台。探針當時的理由是 `cmd/sideeye` 骨架不引用 mygo，單獨編譯它不能證明 mygo 可用；現在 `go list -deps ./cmd/sideeye` 已含 `egoist/mygo`、`Cyenoch/mygoui`、`modernc.org/sqlite` 與 `internal/gui`，三平台編譯本身就涵蓋這些依賴。`internal/spike/uiprobe`（使用視窗選項與 `SetInputRegion`、`Panel`、`DragWindow`、`Spring`、`Animate`、`Keyframes`、`ui.Image`）與 `windowprobe` 仍在樹中，依第 8 節 M2 實機驗證後再統一清理並 `go mod tidy`。

單次建置的檔案大小（含符號表，未 strip）：

| 目標 | `sideeye`（2026-12-07，骨架，未連結 mygo） | `uiprobe`（2026-12-07） | `sideeye`（2026-12-08，現況） |
|---|---|---|---|
| darwin/arm64 | 2.5 MB | 23.0 MB | 29,612,178 位元組（約 28.2 MiB） |
| windows/amd64 | 2.6 MB | 24.8 MB | 31,675,392 位元組（約 30.2 MiB） |

前兩欄是歷史基線：`uiprobe` 的大小是 mygo、mygoui、sqlite 一起連結的結果，骨架 `sideeye` 不含它們。現況欄是接上 GUI、審查管線與帳本後的單次建置，不再與骨架比較。待機記憶體預算（50 MB）的實測與口徑決議見 7.5。

## 5. 尚未驗證，與可能影響規格的發現

**macOS 的實測已完成，結果見 7.5。** 以下項目在實測前只讀過原始碼文件；macOS 欄位已有結果，Windows 11 與繁中字型 fallback 仍未驗證：

- 透明背景是否真的透明（macOS 已通過，見 7.5）、置頂是否蓋過全螢幕 app（未測）。
- `SetInputRegion` 區域外點擊是否穿透到後方視窗（macOS 已通過），區域內拖曳是否正常（守衛的拖曳案例已涵蓋按住拖出圓外，見 7.5）。
- 閒置 CPU 與記憶體（macOS 已量測，見 7.5）。
- 繁中字型 fallback（未測）。

**紅旗：DWM 殘影假設與 mygo 文件相左。** `SetInputRegion` 的文件註解（`window.go` 約 1444 至 1466 行）直接把桌寵當成設計目標：「frameless, transparent window always on top: its character and speech bubble take clicks, and the rest of the screen works as if the window were not there」。同一段註解說明各平台實作：

- Linux：真正的輸入形狀（X11 SHAPE 或 Wayland input region）。
- macOS 與 Windows：不裁切輸入形狀，而是整個視窗在指標進入區域時接收滑鼠、離開時整窗穿透。macOS 靠移動事件，Windows 在視窗顯示期間每個時脈（15.6 ms）被詢問一次。
- 按住按鈕時保持目前狀態，所以從角色開始的拖曳會在角色上結束。

影響：

1. 單視窗動態改輸入區域是 mygo 官方支援的用法，最初的 DWM 殘影假設沒有文件支持。`SPEC.md` 2.3 已把雙視窗的理由改為焦點與啟用行為不同（`Panel`）加上視窗尺寸，DWM 殘影標為待 Spike 驗證。
2. Windows 的 15.6 ms 輪詢是閒置 CPU 的真實成本，要在 M1 Spike 量測，並影響「待機事件驅動」的目標能否達成。

**SQLite 兩條路。** `modernc.org/sqlite` 是純 Go（轉譯 C），體積較大。mygo 也內建 `plugins/sqlite`，它的核心是用 Zig 寫的原生模組，預先編譯好隨平台發布（文件稱建置時不需要 cgo、C 編譯器或 Zig），Go 端用 `sqlite.Open`。這代表建置時會取用預編譯二進位，供應鏈與離線建置要另外評估。`modernc.org/sqlite` 已實際用於稽核日誌與決策帳本（`internal/audit`、`internal/ledger`，都是 `CGO_ENABLED=0` 純 Go 編譯）；與 mygo `plugins/sqlite` 的體積與記憶體比較至今沒有實測，仍列為待實測，目前沒有切換計畫。

**版本風險。** mygo 與 mygoui 都是 0.x，且 mygoui 目前編譯所需的 mygo 版本落後 mygo 最新版兩個次版本。升版時需要重跑 `scripts/cross-build.sh` 與 M1 Spike。

## 6. 下一步（已由第 8 節取代，保留為歷史記錄）

1. M1 末段做 30 分鐘透明穿透 Spike，在 macOS 與 Windows 11 各確認第 5 節的未驗證項目，並把結果補回本文。
2. Spike 後刪除 `internal/spike/uiprobe`。
3. 量測待機記憶體與 CPU，更新 `SPEC.md` 1.3 的預算表。

## 7. M1.5 Spike：透明穿透與 Panel 焦點

### 7.1 執行規則

無頭開發環境僅限開發、編譯與單測。啟動 mygo GUI 視窗、點擊穿透與焦點驗證、桌寵截圖，一律在 GUI 實測環境由維護者執行。原因：這些測試會搶畫面、滑鼠與鍵盤焦點。

在無頭開發環境上，本節的程式只做了 `go vet`、`go build`（darwin/arm64、windows/amd64、linux/amd64）。

### 7.2 Spike 程式

`internal/spike/windowprobe/main.go`，與 `uiprobe` 分開，不動 M1-A 的任何套件。實測結果已寫回本文（7.5）；程式先保留，待 M2 正式落地或切入新庫後統一清理。

- 桌寵視窗：160x160 DIP，`Transparent`、`Frameless`、`AlwaysOnTop`、`SkipTaskbar`、`DisableShadow`、`Hidden: true`。預設也是 `Panel`（非啟用視窗，點它不會讓 SideEye 變成前景 app），`-pet-panel=false` 改為一般視窗做對照。事件監聽註冊完才呼叫 `ShowInactive()`，建立與顯示都不取鍵盤。點擊時的鍵盤行為見本節末的「桌寵與鍵盤」。
- 輸入區域：`SetInputRegion(circleRegion(80, 80, 48, 4))`。圓心在視窗內 (80,80)，半徑 48，以每條 4 DIP 高的 24 個橫條近似，每個矩形都完整落在圓內，圓外的透明角落不收滑鼠。`main_test.go` 的 `TestCircleRegionBoundary` 在無頭環境逐點掃過 160x160 視窗：圓外每個整數點都不被涵蓋（含四個透明角落與 (32,32)），距圓周 `step+1` 以內往圓心的點都被涵蓋，鋸齒只出現在最外 5 圈。視窗在螢幕 (400,300) 時，圓外點 (435,335) 對應視窗內 (35,35)。角色以 `Element.Draw` 的 `Painter.Fill` 畫成圓，hover 變橘色。繪製與輸入區域共用 `radius`（48）與 `step`（4），`-breathe` 只調亮度，不改圓的位置與半徑，所以靜態與呼吸態的輸入區域相同，不需要逐幀更新。
- Detail Card：`WindowOptions{Panel: true, Hidden: true}`，內容是 mygoui 的 `Card`、`CardHeader`、`CardTitle`（「焦點測試」）、`CardDescription`（「輸入文字，確認鍵盤在這張卡片」）、`CardContent`、`form.Input`（標籤「測試文字」）、`CardFooter`、`Button`（「關閉」）。點角色呼叫 `Show()`。關閉路徑與 mygo launcher 範例一致：`OnClose` 內 `PreventDefault()` 後 `Hide()`（Esc 與 Cmd-W），`OnBlur` 內 `Hide()`（點外部），另有關閉鈕。`App.OnBeforeQuit` 設旗標、`App.OnQuitCanceled` 清旗標，退出中 `OnClose` 不攔截，否則 `App.Quit` 與 SIGTERM 會被取消。
- App：`SetActivationPolicy(ActivationPolicyAccessory)`（無 Dock 圖示），`OnWindowAllClosed` 空函式。
- 旗標：`-x`、`-y` 桌寵位置（預設 400、300）；`-breathe` 讓角色每幀重畫（`AnimationFrame()`），預設為靜止待機；`-pet-panel`（預設 true）；`-pet-guard`（預設 true，見「桌寵與鍵盤」）。
- 事件日誌：每行 `spike t=<毫秒> <事件>` 寫到 stderr。事件有 `ready`、`pet.show`、`pet.focus`、`pet.blur`、`pet.hover=true|false`、`pet.click`、`card.open`、`card.show`、`card.hide`、`card.focus`、`card.blur`、`card.close(Esc/Cmd-W) quitting=<bool>`、`card.closeButton`、`card.input len=N markers=[...]`、`pet.guard hide+showInactive`、`app.beforeQuit`、`app.quitCanceled`、每 2 秒一行 `frames_per_s=N`。卡片輸入只記字數與預定標記 `c1`、`c2`、`c3` 是否出現，不記原文，避免誤把使用者打的密碼或 token 寫進 stderr；`TestInputSummaryHidesText` 驗證原文不會進日誌。`card.open` 在呼叫 `Show()` 之前記錄，所以它一定排在 `card.show` 與 `card.focus` 之前。`frames_per_s` 數的是桌寵 `Draw` 回呼次數。

本節用到的真實符號（mygo v0.11.1 的 `window.go`，mygoui v0.3.1）：

| 符號 | 位置 |
|---|---|
| `WindowOptions.Panel`、`.Hidden`、`.Transparent`、`.IgnoreMouseEvents` | `window.go:238`、`:105`、`:170`、`:213` |
| `(*Window).SetInputRegion`、`Show`、`ShowInactive`、`Hide`、`Focus`、`IsFocused`、`IsVisible`、`SetPosition`、`Position` | `window.go:1466`、`:1038`、`:1061`、`:1102`、`:1126`、`:1132`、`:1123`、`:1323`、`:1332` |
| `OnClose`、`OnFocus`、`OnBlur`、`OnShow`、`OnHide` | `window.go:2270`、`:2276`、`:2279`、`:2282`、`:2285` |
| `(*Application).OnBeforeQuit`、`OnQuitCanceled` | `app.go:589`、`:606` |
| `ui.Element.Hovered`、`Clicked`、`Draw`、`Cursor` | `ui/api_gen.go:5807`、`:4401`、`:5105`、`:4725` |
| `mygoui.Card`、`CardHeader`、`Button`、`form.Input`、`theme.Apply` | `card.go:78`、`:109`；`button.go:200`；`form/input.go:160`；`theme/theme.go:178` |

`SetInputRegion` 文件重點（`window.go` 約 1444 至 1466 行）：區域外的按下、移動與滾輪穿透到後方，`SetIgnoreMouseEvents` 優先於它；macOS 與 Windows 以整窗切換實作，按住按鈕時保持目前狀態。`Panel` 文件重點（`window.go` 約 225 至 238 行）：浮在所有 app 之上、含全螢幕，不進 Dock 與 app 切換器，macOS 上顯示或聚焦時取得鍵盤但不啟用 app，隱藏時把鍵盤還給原本的 app。

桌寵與鍵盤（原始碼核對，mygo v0.11.1，尚未執行）：

- `WindowOptions` 沒有 `Focusable`。`window.go:804` 建立一般視窗時把平台選項 `Focusable` 固定寫死為 true，只有 `NewFlyout` 在 `window.go:718` 用 `FlyoutOptions.Focusable` 覆蓋。
- macOS 的視窗類別 `MyGoWindow` 與 `MyGoPanel` 的 `canBecomeKeyWindow` 都固定回傳 true（`internal/darwin/window.go:2566`、`:2575`），Panel 另設 `setBecomesKeyOnlyIfNeeded:0`（`:288`）。所以公開 API 沒有辦法讓一般視窗或 Panel 拒絕成為 key window。
- 只有 Flyout 可以不取鍵盤（`FlyoutOptions.Focusable` 為 false 時鍵盤留在 Parent），但它必須掛在 Parent 視窗或 Tray 上，隨 Parent 移動與關閉，不能當獨立的桌寵視窗。
- 因此：待機與 `ShowInactive()` 不會取得鍵盤；點擊桌寵時，Panel 會成為 key window 但不啟用 app，一般視窗會啟用 app。這是 mygo 的限制，Spike 只能補救。補救作法是 `-pet-guard`：桌寵取得鍵盤後，等滑鼠放開且卡片沒有開啟，過 300 毫秒才 `Hide()` 再 `ShowInactive()`，依 Panel 文件把鍵盤還給原本的 app。守衛是一個狀態機：每次取得鍵盤產生新的代數，計時器只對自己那一代有效，失去鍵盤（`OnBlur`）或開卡都讓進行中的計時器作廢。按住狀態：`Element.ObserveInput` 在指標按下事件送達的當下（下一次建置之前）就把守衛設為按著；只有 view 建置時讀到的 `Element.PressedButton()`（按下期間不論指標去哪都為真）為 false 才清除。放開事件本身不清除：放開之後、處理 `Clicked()`（開卡會讓守衛作廢）的那次建置結束之前，保護必須還在，否則計時器區塊可能插在放開事件與處理點擊的建置之間而隱藏桌寵。建置與計時器區塊都在主執行緒，一次建置跑完之前區塊不會插進來，所以由建置清除就涵蓋到 `Clicked()` 處理完。不用 `Element.Pressed()`，原始碼（`ui/input.go` 的 `Pressed`）在指標離開元素範圍時就回傳 false，拖出圓外按著會被誤判為已放開。`ObserveInput` 只觀察不攔截（`ui/handler.go`），不影響 `Clicked()`；它只看得到元素上的按下與放開，在元素外放開沒有事件，所以清除一律靠放開後的那次建置讀 `PressedButton()`；放開一定會觸發建置（按下狀態改變）。計時器 300 毫秒後在主執行緒登記檢查並強制重建，再過 60 毫秒於同一個 `mygo.RunOnMain` 區塊內完成代數比對、按住檢查、`IsFocused` 與卡片可見檢查、`Hide()`、`ShowInactive()`；焦點、失焦、開卡、指標事件與 view 建置都在主執行緒，這段區塊執行時它們不會插進來。判斷還要求登記之後至少建置過一次，避免用到登記之前的舊按鍵狀態。仍按著或沒有新建置就每 360 毫秒左右重排同一代；觸發後該代立即作廢，不會連續觸發。桌寵視窗的輸入區域在圓內，圓在角色元素之內，所以按在圓上的按下一定會被 `ObserveInput` 看到。無頭單測：`TestGuardStaleTimer`、`TestGuardWaitsForRelease`、`TestGuardNeedsFreshBuild`、`TestGuardCancel`、`TestGuardPointerDownBeforeBuild`（按下事件到、建置未到）、`TestPointerEventNoBuild`（放開事件不清除按著）、`TestObserveInputProtectsBeforeBuild`（以 `ui.NewTester` 走真實 `petView`，在按下事件送達、建置之前呼叫 `fire` 必須回傳等待；拿掉 `ch.ObserveInput(p.pointerEvent)` 這行會失敗）、`TestGuardHoldsUntilClickedHandled`（放開事件送達到處理 `Clicked()` 的建置之間 `fire` 不得隱藏，開卡後該代作廢；改回放開即清除會失敗）、`TestGuardHidesAfterNonClickRelease`（在圓外放開，建置清除按著之後才允許隱藏）、`TestPetViewPointerWiring`（以 mygo 的無頭 `ui.NewTester` 走真實 `petView`，不開視窗：按下圓心、拖出元素範圍仍按著、在元素外放開、系統取消按下，守衛都看到正確狀態；把 `PressedButton` 換回 `Pressed` 會讓它失敗）、`TestRunGuard`（含 Hide 同步觸發 `OnBlur` 的重入）、`TestGuardSerializedStress`（單執行緒執行器加 `-race`，每一代最多隱藏一次，作廢後不隱藏）。點擊後卡片會開啟，鍵盤由卡片接手，此時守衛不動作。
- `Blur()` 在 macOS 的實作只是 `orderBack:`（`internal/darwin/window.go:1467`），不保證鍵盤回到原本的 app，所以沒有採用。
- 補救是否有效、`Hide` 與 `ShowInactive` 是否讓桌寵閃一下，已在 GUI 實測環境實測（7.4 項目 C），結果與決議見 7.5。「桌寵會短暫取得鍵盤」要記進 `SPEC.md` 2.3 的風險。

### 7.3 規則生效前的初步觀察（無頭開發環境，單次，已由 7.5 取代）

在收到「無頭開發環境不跑 GUI」規則前，已在該環境靜態待機模式啟動過一次約 80 秒，之後立即結束並刪除當次截圖與日誌。以下不計入驗收，只提供 GUI 實測環境實測時的對照與提醒：

| 項目 | 觀察 |
|---|---|
| 透明 | 肉眼看到藍色圓形角色，後方下層視窗可見。已刪除截圖，GUI 實測環境要重拍 |
| 待機 CPU | `ps` 與 `top` 皆 0.0% |
| 待機畫面更新 | 啟動後第一個 2 秒窗口 0.5 次繪製，之後每個窗口 0 次，即事件驅動 |
| 待機 RSS | `ps -o rss`：約 113.8 MB，超過 50 MB 目標 |
| 實體記憶體 | `footprint` 的 `phys_footprint`：37 MB；`top` 的 MEM：37 MB |
| 啟動焦點 | 啟動 400 毫秒內記錄到 `pet.focus`，約 4 秒後 `pet.blur`。桌寵視窗在建立時曾成為 key window，原因未判定（Accessory app 首個視窗）。那次的桌寵視窗是一般視窗且直接顯示。現在的程式改為 `Hidden` 建立、`ShowInactive()` 顯示並預設用 `Panel`，是否消除要在 GUI 實測環境重驗（7.4 項目 C 待機） |

重點是 RSS 與 `phys_footprint` 差 76 MB。`ps` 的 RSS 含 Metal、AppKit 等共享映射頁，`phys_footprint` 是 Activity Monitor 顯示的記憶體。50 MB 目標的口徑已由維護者決議，見 7.5。

另外，合成滑鼠與鍵盤事件（CGEvent）需要輔助使用權限。該環境的終端機沒有，所以點擊與鍵盤測試當時無法注入，穿透與焦點歸還完全未測。

### 7.4 驗收步驟（GUI 實測環境）

前置：GUI 實測環境在專案目錄，`go version` 為 1.27.3（允許自動切換工具鏈）。要用腳本注入點擊與按鍵時，驅動程序（終端機或 cua-driver）需有輔助使用權限；沒有就請維護者手動點擊與打字。截圖放在桌面乾淨處，避免拍到私人內容。

每一輪都用新的日誌檔與全新的進程。下面的 `<round>` 換成 `idle`、`breathe`、`noguard` 等名稱。

```sh
CGO_ENABLED=0 go build -o /tmp/sideeye-m15-windowprobe ./internal/spike/windowprobe

# 查前景 app，輸出 bundle=<bundle id> 與 pid=<pid> 兩行
front() { lsappinfo info -only bundleid -only pid "$(lsappinfo front)" | sed -n 's/.*bundleID="\([^"]*\)".*/bundle=\1/p; s/.*pid = \([0-9]*\).*/pid=\1/p'; }
# 讀 TextEdit 文件內容
textedit() { osascript -e 'tell application "TextEdit" to get text of document 1'; }
```

`lsappinfo` 的實際輸出是多行：`bundleID="com.apple.TextEdit"` 與 `pid = 574` 各占一行，沒有 bundle 的程序顯示 `bundleID=[ NULL ]`。測試用的 probe 是裸執行檔，沒有 bundle id，所以前景判準分兩條：TextEdit 為前景看 `bundle=com.apple.TextEdit`；probe 為前景看 `pid=$PID`，此時沒有 `bundle=` 那行。

啟動進程與背景取樣放在同一個步驟，見後面的「背景取樣」；第二輪在啟動命令加 `-breathe`，對照輪加 `-pet-guard=false` 或 `-pet-panel=false`。

前景只能判斷哪個 app 是啟用中，分不出同一個 app 內桌寵與卡片誰拿鍵盤。項目 C 的每一條因此要三個來源一起成立：probe 日誌的 `pet.focus`、`card.focus`、`card.input` 事件順序，前景 app，TextEdit 文件內容。

卡片開啟期間的紀律：Detail Card 在 `OnBlur`（失去鍵盤）時會自己關閉，所以卡片開著的時候，任何會讓別的視窗取得鍵盤的動作都會把它關掉，測試因此失效。具體要求：

- 卡片開啟期間不切到終端機、不執行任何前景查詢（`front`、`osascript`、`screencapture` 的互動模式都不行）。
- 前景值不在關卡中即時查，改從背景取樣檔讀：取樣程序每秒記一次前景，事件行給出時間戳，關卡結束後用事件時間對回取樣行，核對卡片開著的那幾秒前景是否仍是 TextEdit。
- `textedit` 讀文件內容只在一個關卡完成之後做：卡片已關閉、`E` 標記已打完，才切到終端機讀取並核對。讀完後下一個關卡要重做前置。
- 需要截圖的項目（A、卡片截圖）用 `sleep 5; screencapture ...` 先在背景排程，再回到測試操作，不要在卡片開著時切出去下指令。

每輪結束後必須清掉進程，再開下一輪，避免殘留進程干擾量測與焦點判斷。SIGTERM 等同 `App.Quit`，會跑 `OnBeforeQuit` 與 `OnClose`。只送一次，第二次 SIGTERM 會讓 mygo 直接結束進程並回傳 143，無法分辨 Quit 是否正常。這一段在所有測試操作與取樣判讀都做完、回到終端機之後才執行。

```sh
now() { perl -MTime::HiRes=time -e 'printf "%.3f\n", time'; }
T0=$(now); kill -TERM $PID
while kill -0 $PID 2>/dev/null; do [ "$(echo "$(now) - $T0 > 6" | bc)" = 1 ] && break; sleep 0.1; done
echo "SIGTERM 到退出 $(echo "$(now) - $T0" | bc) 秒"
if kill -0 $PID 2>/dev/null; then echo "Quit 被取消或卡住"; kill -KILL $PID; else wait $PID; echo "exit code $?"; fi
kill $SAMPLER $LOGGER $WATCHER $(cat $WPID) 2>/dev/null; pkill -f "tail -F $LOG"   # 停掉背景取樣；只殺本輪計時器 PID，tail 路徑含本輪日誌檔名；tail 與計時器結束後監看迴圈讀到 EOF 自己離開
sleep 1; pgrep -fl "sideeye-m15-windowprobe|tail -F $LOG"; kill -0 $(cat $WPID) 2>/dev/null && echo "計時器殘留"   # 應沒有輸出
grep -E "app.beforeQuit|app.quitCanceled|quitting=" $LOG
```

通過標準：`app.beforeQuit` 出現；開過卡片時有 `card.close(Esc/Cmd-W) quitting=true`，沒有 `app.quitCanceled`；exit code 為 0；上面量到的 SIGTERM 到退出耗時不超過 3.0 秒，並把實測秒數寫進結果。3.0 秒是這份手冊的驗收門檻，只看實測耗時。mygo 自己有一個 `stopGrace`（`app.go`，3 秒）後備等待上限，從 quit 流程跑完後才計時；它是否被觸發無法從耗時區間反推，本手冊不做這種推論。耗時超過門檻就記為不通過，並附日誌，找原因另行處理。

桌寵視窗在螢幕 (400,300) 到 (560,460)，圓形角色圓心 (480,380)、半徑 48；螢幕座標單位為點（DIP）。元素方塊（hover 的判定範圍）是 96×96，位於螢幕 (432,332) 到 (528,428)。測點：圓心 (480,380) 與 (520,380) 在圓內；(435,335) 在元素方塊內但在圓外，用來驗證穿透，hover 仍為 true；(410,310) 在視窗內、元素方塊外，用來驗證 `pet.hover=false`。

測試目標 TextEdit 的前置，每次開始項目 B 與 C 之前都要重做，手動點擊也一樣。順序很重要：先讓 TextEdit 成為前景，最後才放游標，之後不能再點文件區，否則游標會被測試步驟自己移走。

1. 設為純文字（格式選單的「製作純文字」），關閉自動更正與自動大寫。
2. 把 TextEdit 視窗放在桌寵正後方，標題列要露出來。點 TextEdit 的標題列讓它成為前景（點標題列不會移動文件游標），確認 `front` 輸出 `bundle=com.apple.TextEdit`。
3. 在 TextEdit 內用鍵盤全選刪除，打 `AB`，按一次左方向鍵，讓游標落在 A 與 B 之間。這一步只用鍵盤，不點文件區。
4. 用 `textedit` 確認回傳 `AB`；回傳其他內容就回到第 3 步。游標位置無法用指令讀出，所以每次 C 項目結束時的文字（例如 `AE1B`）就是游標位置的證明：字落在 A 與 B 之間才算游標沒被動過。

項目 B 的步驟 2 會點穿桌寵點到 TextEdit 文件區，游標因此移動，做完 B 要從第 3 步重做前置再進項目 C。

| 項目 | 步驟 | 通過標準 |
|---|---|---|
| A 透明 | `screencapture -x -R 400,300,160,160 /tmp/sideeye-m15-spike-idle.png` | 只見圓形角色，四角與周圍透出 TextEdit，沒有黑底、白底、陰影或邊框 |
| B 穿透 | 1. 游標移到 (480,380)，再移到 (410,310)。2. 點 (435,335)。3. 點 (480,380) | 1. 日誌 `pet.hover=true`，移到 (410,310) 後 `pet.hover=false`（移到 (435,335) 仍在元素方塊內，hover 不會變 false，這是預期）。2. 沒有 `pet.click`，點擊穿透到 TextEdit：`front` 為 `bundle=com.apple.TextEdit`，游標移到被點的位置。3. `pet.click`、`card.open`，之後有 `card.show` 與 `card.focus`（兩者先後順序不拘） |
| B2 啟用對照 | 前置完成後，預設輪（桌寵為 Panel）點 (480,380)，不要即時查前景。再以 `-pet-panel=false` 新開一輪，重做一次 | 預設輪：從取樣檔對回 `pet.click` 事件時間，點桌寵後前景仍為 `bundle=com.apple.TextEdit`。對照輪：取樣檔裡前景是否變成 `pid=$PID`，作為桌寵不能用一般視窗的證據或反證 |
| C 焦點，Esc | 前置完成。點 (480,380) 開卡，截圖 `/tmp/sideeye-m15-spike-card.png`（開卡前先以 `( sleep 6; screencapture -x -R 380,280,560,320 /tmp/sideeye-m15-spike-card.png ) &` 在背景排程）。點卡片輸入框，打 `c1`。按 Esc。打 `E1`。關卡結束後才切到終端機讀 `textedit` | 日誌順序：`pet.click`、`card.open`，之後 `card.show` 與 `card.focus` 兩者先後不拘（`card.open` 在 `Show()` 之前記錄，一定最先）。`pet.focus` 若出現，要在 `card.focus` 之前。取樣檔對回 `card.open` 到 `card.hide` 之間，前景仍為 `bundle=com.apple.TextEdit`。`c1` 進卡片：日誌 `card.input len=2 markers=[c1]`。Esc 後 `card.close(Esc/Cmd-W) quitting=false`、`card.hide`。Esc 之後可能短暫出現 `pet.focus`（已實測，桌寵視窗在卡片關閉後短暫取得鍵盤），守衛會在約 0.36 至 1.25 秒內拉回（`pet.guard hide+showInactive`、`pet.show focused=false`）；等 Glass 響了才打 `E1`，這時日誌沒有新的 `card.input`，`front` 仍為 TextEdit，`textedit` 為 `AE1B`。`E1` 沒進 TextEdit 時，記錄是卡片、桌寵還是別處收到，並用 `-pet-guard=false` 重做對照 |
| C 焦點，關閉鈕 | 重做前置。開卡，打 `c2`（日誌 `len=4 markers=[c1,c2]`），點「關閉」，打 `E2`。關卡結束後才讀 `textedit` | `card.closeButton`、`card.hide`，之後可能短暫出現 `pet.focus`，守衛拉回（Glass）後才打 `E2`，沒有新的 `card.input`；`textedit` 為 `AE2B` |
| C 焦點，點外部 | 重做前置。開卡，打 `c3`（日誌 `len=6 markers=[c1,c2,c3]`），點 TextEdit 標題列（不會移動文件游標），打 `E3`。關卡結束後才讀 `textedit` | `card.blur`、`card.hide`，之後沒有新的 `card.input`，若出現 `pet.focus` 等守衛拉回後再打 `E3`；取樣檔裡 `card.hide` 之後前景為 TextEdit，`textedit` 為 `AE3B` |
| C 守衛，卡片接手 | 前置完成。只在桌寵上按下並放開滑鼠開卡，卡片開啟後 1 秒內不碰任何東西 | 卡片接手時日誌沒有 `pet.guard`（開卡讓守衛計時器作廢） |
| C 守衛，觸發 | 前置完成。在 (480,380) 按下滑鼠不放，移到 (600,520)（圓外）仍按著 1 秒，再放開。**等到聽見 Glass 提示音才打 `E4`**：提示音由背景監看程序在日誌依序出現 `pet.guard hide+showInactive` 與同一輪其後的 `pet.show focused=false` 時播放；`pet.show` 若是 `focused=true` 表示恢復顯示後桌寵仍有鍵盤，播 Basso（見下方背景取樣區塊），不要一看到 `pet.guard` 就開始打字，也不要憑感覺。放開後 15 秒內沒有聽到 Glass，聽到 Basso，表示守衛沒有完整恢復，不要打 `E4`，記錄為發現並附日誌。關卡結束後才讀 `textedit`。重做前置後再以 `-pet-guard=false` 重做一次 | 這是守衛的正向案例，按下沒有點擊所以不會開卡。按著期間日誌有 `pet.focus`、沒有 `pet.guard`（按著守衛不動作，不吃掉點擊；拖出圓外後仍按著也一樣，因為按下由 `ObserveInput` 立即記錄、拖出後由 `PressedButton` 維持）。放開後約 0.4 至 1 秒內有 `pet.guard hide+showInactive`，接著 `pet.show focused=false`；兩者都到才算守衛完整觸發與恢復顯示。沒有 `pet.click`、`card.open`。守衛恢復之前打的字不算數，守衛執行中打字會讓結果無法判讀。取樣檔裡這一段前景維持 TextEdit，`E4` 進 TextEdit，`textedit` 為 `AE4B`。若按下時沒有任何 `pet.focus`，表示桌寵點擊並不取得鍵盤，守衛沒有東西要還，照實記錄為發現（監看程序只在 `pet.focus` 之後才開始計時，這種情況不會有任何提示音）。`-pet-guard=false` 對照：沒有守衛，`pet.focus` 後 15 秒會聽到 Basso，這是預期；記錄 `pet.focus` 之後 `E4` 去了哪裡 |
| C 待機 | 貼上背景取樣區塊後，不碰滑鼠與鍵盤閒置 60 秒 | 見下方背景取樣的判準；日誌 `pet.show` 那行 `focused=false`。`ShowInactive()` 後約 12 毫秒內會出現短暫的 `pet.focus`（已實測），守衛於 0.36 至 1.25 秒內拉回；拉回之後閒置期間沒有新的 `pet.focus` |
| D 資源，靜態 | 使用背景取樣檔中待機階段的資料，再加：`footprint -p $PID \| grep phys_footprint`、`top -l 5 -s 2 -pid $PID -stats pid,cpu,mem,rsize`，日誌取 `frames_per_s` | 回報 RSS 與 `phys_footprint` 兩個口徑；CPU；待機 FPS |
| D 資源，呼吸動畫 | 以 `-breathe` 重跑 C 待機與上列量測 | 回報 FPS 與 CPU；對照規格 1.3 的 15 至 20 FPS 與 60 FPS 目標。確認呼吸時圓的大小不變，測點 (435,335) 仍穿透、(410,310) 仍為 hover=false |
| D 資源，卡片開啟 | 開卡後再量 `ps` 與 `footprint` | 與待機的差值 |

背景取樣與啟動進程放在同一個貼上的區塊，整輪不需要再回終端機打標記，因為切到終端機會讓終端機成為前景，搶走 TextEdit 的前景與鍵盤，這正是要量測的東西。階段不靠手動標記：取樣程序同時把 probe 日誌的每一行（`ready`、`pet.hover`、`pet.click`、`card.*`、`pet.guard`）用背景管線合併進取樣檔，事件與前景、rss、cpu 在同一條時間軸上。基準也在啟動之前就開始：區塊先把 TextEdit 帶到前景（`activate` 不會移動文件游標），取樣 5 秒之後才啟動 probe。

```sh
FLAGS=""                      # 第二輪 -breathe，對照輪 -pet-guard=false 或 -pet-panel=false
LOG=/tmp/sideeye-m15-spike-<round>.log; SMP=/tmp/sideeye-m15-spike-<round>-sample.log; PIDF=/tmp/sideeye-m15-spike-<round>.pid
: > $LOG; : > $SMP; rm -f $PIDF
osascript -e 'tell application "TextEdit" to activate'; sleep 1
SECONDS=0
( while :; do echo "+${SECONDS}s $(front | tr '\n' ' ') $(ps -o rss=,%cpu= -p "$(cat $PIDF 2>/dev/null || echo 0)" 2>/dev/null)"; sleep 1; done >> $SMP ) &
SAMPLER=$!
( tail -F $LOG 2>/dev/null | while IFS= read -r l; do echo "+${SECONDS}s # $l" >> $SMP; done ) &
LOGGER=$!
WPID=${LOG%.log}-tick.pid     # 本輪計時器 PID，清理只認它，不用全域 pkill 誤殺其他輪次
( { tail -F "$LOG" 2>/dev/null & perl -MTime::HiRes=time,sleep -e 'open F, ">", shift; print F $$; close F; $|=1; while (1) { printf "__tick %d\n", time*1000; sleep 0.25 }' "$WPID"; } | {
    now=0; armed=; g=0       # 守衛監看：只靠聲音通知，不碰前景。時間只信 perl 每 0.25 秒印的毫秒時間戳，不靠 sleep 次數累計
    while IFS= read -r l; do case $l in
      "__tick "*) now=${l#__tick };;
      *pet.focus*) [ "$now" -gt 0 ] && armed=$now; g=0;;
      *card.open*) armed=; g=0;;                      # 開卡接手，守衛不會觸發
      *"pet.guard hide"*) [ -n "$armed" ] && g=1;;    # 本輪已逾時、完成或被開卡取消（armed 為空）就不再接受，遲到的 guard 與 show 不會反轉成 Glass
      *pet.show*) if [ "$g" = 1 ]; then case $l in
          *"pet.show focused=false"*) afplay /System/Library/Sounds/Glass.aiff;;   # 同一輪守衛隱藏後恢復顯示，且沒有鍵盤
          *) afplay /System/Library/Sounds/Basso.aiff;;                            # 恢復顯示卻仍有鍵盤：守衛沒有完整恢復
        esac; armed=; g=0; fi;;
    esac
    if [ -n "$armed" ] && [ $((now-armed)) -ge 15000 ]; then afplay /System/Library/Sounds/Basso.aiff; armed=; g=0; fi   # 逾時，誤差約 0.25 秒
    done; } ) &
WATCHER=$!
sleep 5                       # 啟動前基準：這 5 秒的前景就是基準值
/tmp/sideeye-m15-windowprobe $FLAGS 2>>$LOG &
PID=$!; echo $PID > $PIDF
```

貼上之後直接做測試操作（TextEdit 已在前景，前置步驟 3、4 要在貼上區塊之前完成，因為它們需要終端機）。取樣檔的行有兩種：前景行 `+秒數s bundle=... pid=... rss(KB) cpu(%)`，前景為 probe 時沒有 `bundle=`；事件行 `+秒數s # spike t=... <事件>`。

取樣判準，在全部測試做完回到終端機之後判讀：

- 前景集合：`grep -v ' # ' $SMP | awk '{print $2,$3}' | sort -u`，出現的值只能是 TextEdit 與你的終端機 app。終端機只會出現在最後幾行，因為你切回去打判讀指令。出現第三種值，尤其是 probe 的 pid（`grep -v ' # ' $SMP | grep -c "pid=$PID "` 不為 0），就是搶焦點，用事件行對回是哪個操作之後。
- 啟動階段：`ready` 事件行之前（基準）與之後 5 秒內前景維持 TextEdit。
- 待機階段：`ready` 到第一個 `pet.hover` 事件之間，rss 與 cpu 平穩，cpu 接近 0，並餵給 D 項目。
- 三條關閉路徑與守衛：Esc、關閉鈕、點外部、守衛觸發各自的事件行前後，前景維持 TextEdit。

取樣期間不要做測試步驟以外的操作，否則前景變化會被誤認為桌寵搶焦點。

三輪結果、截圖路徑（`/tmp/sideeye-m15-spike-*.png`，不入版）與任何 mygo 的坑，補寫回本節。

Windows 11 的同組測試另做，判準與 macOS 不同：沒有 `lsappinfo`，前景以前景視窗的進程名判斷，目標程式用記事本。下列腳本依 Win32 API 文件撰寫，尚未在 Windows 執行過。

```powershell
Add-Type -Namespace W -Name U -MemberDefinition '[DllImport("user32.dll")] public static extern IntPtr GetForegroundWindow(); [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint p);'
function Front { $p = [uint32]0; [void][W.U]::GetWindowThreadProcessId([W.U]::GetForegroundWindow(), [ref]$p); (Get-Process -Id $p).ProcessName }
```

Windows 的通過標準：不要求卡片開啟時前景仍是 `notepad`，因為文件只說 `Panel` 在 macOS 不啟用 app，Windows 要實測才知道，開卡時的 `Front` 輸出照實記錄。要求的是卡片以 Esc、關閉鈕、點外部關閉後，`Front` 回到 `notepad`，打字進記事本原本的游標位置，並且同樣用 probe 日誌確認沒有新的 `pet.focus` 與 `card.input`。穿透測點與 macOS 相同，另外要記錄 `SetInputRegion` 在 Windows 的整窗切換是否造成殘影與閒置 CPU（15.6 ms 輪詢）。

### 7.5 實測結果與維護者決議

實測環境：darwin/arm64、go1.27.3、1920x1080、scale 1；mygo v0.11.1、mygoui v0.3.1。依 7.4 的步驟在 GUI 實測環境執行，結果如下。

**透明與穿透：通過**

- 透明無框且去陰影成立：背景 TextEdit 的 24 行文字從圓外四角透出，沒有黑底、白底或殘影，呼吸模式同樣成立。
- 圓外窗內點 (435,335) 確實穿透到 TextEdit（含呼吸模式）；圓心 (480,380) 命中桌寵並開卡。
- 驗收測點修正：hover 以 96×96 元素方塊計算，(435,335) 仍在方塊內，不會讓 `pet.hover` 變 false。`pet.hover=false` 的測點改為方塊外的 (410,310)，7.4 項目 B 已同步。

**Panel 焦點隔離與 `-pet-guard`：功能通過，保留已知限制**

- 預設 `Panel`：開卡期間前景維持原 app（TextEdit）。`-pet-panel=false` 對照會搶走前景，證實桌寵與卡片必須用 `Panel`。
- 守衛把鍵盤還給原 app，四條路徑都成功：Esc（`AE1B`）、關閉鈕（`AE2B`）、點外部觸發 `OnBlur`（`AE3B`）、按住拖曳 3 秒後放開（`AE4B`）。`SIGTERM` 到退出 0.13 秒，exit code 0。
- `-pet-guard=false` 對照：啟動後、Esc 關卡後與拖曳後都發生 `pet.focus` 吃掉鍵盤，而 `lsappinfo` 的前景仍顯示原 app。前景 app 因此不能當作鍵盤歸屬的證據；在現有 mygo 行為下 `-pet-guard` 是必要的。
- 判準修正（7.4 已同步）：`ShowInactive()` 之後約 12 毫秒、以及 Esc 與關閉鈕關卡之後，會短暫出現 `pet.focus`，再由守衛在 0.36 至 1.25 秒內拉回。這是已知行為，不是失敗；要等守衛恢復（Glass）才打字。

**維護者決議：先維持守衛，推進後續里程碑**

- 代價：守衛觸發時的 `Hide()` 加 `ShowInactive()` 造成肉眼可見的閃爍，約 250 至 284 毫秒（淡出約 170 毫秒、全透明 50 至 80 毫秒、再彈回），加上約 0.36 秒的焦點交接空窗。
- 決議：接受目前的守衛，繼續 M1/M2；閃爍與交接空窗列為 M2 優化項，或改走上游 PR（讓視窗可設不取 key window）。

**資源：口徑決議與數據**

口徑決議：`< 50 MB` 的記憶體預算正式採用 Activity Monitor 的實佔口徑 `phys_footprint`；`ps` 的 RSS 含 Metal、AppKit 的共享映射頁，只併列供參考，不作達標判定。以下數據在 1920x1080、scale 1 取得：

| 情境 | `phys_footprint` | `ps` RSS | CPU | FPS | 備註 |
|---|---|---|---|---|---|
| 待機（ready 後 112 秒取樣） | 31 至 32 MB（peak 36 至 39 MB） | 77.9 至 108.9 MiB | 0.0%（max 0.3%） | 0.0 | 事件驅動成立 |
| 呼吸動畫（`-breathe`） | 39 MB | 103.9 至 111.8 MiB | 平均 8.6% | 60.0 | M2 須自行節流 `AnimationFrame()` 到 15 至 20 FPS |
| 開卡，待機 | 34 MB（peak 38 MB） | 93.4 MiB | — | — | 開卡延遲約 6 毫秒 |
| 開卡，呼吸 | 39 MB | 105.8 MiB | — | — | 開卡延遲約 270 毫秒 |

`phys_footprint` 全數低於 50 MB，達標。

**實測環境注意事項**：若專案放在外接 exFAT 磁碟，系統會產生 AppleDouble 的 `._*` 檔；建置前要清掉，否則 `go:embed` 會 panic（`scripts/harness-lint.sh` 也會檢查 `._*`）。

## 8. 下一步（取代第 6 節的 M1.5 部分）

1. `SPEC.md` 1.3 預算表（記憶體口徑 `phys_footprint`，呼吸動畫須節流到 15 至 20 FPS）與 2.3 的風險（桌寵短暫取得鍵盤、守衛閃爍 250 至 284 毫秒、焦點交接空窗約 0.36 秒）已同步，此項完成。
2. M2：評估守衛閃爍優化，或對 mygo 提上游 PR（視窗可設不取 key window）。
3. Windows 11 依 7.4 的 Windows 部分補測，並確認 `SetInputRegion` 整窗切換的殘影與閒置 CPU。
4. `internal/spike/windowprobe` 與 `uiprobe` 保留到 M2 正式落地或切入新庫後統一清理，屆時更新 `AGENTS.md` 目錄表。

## 9. 第三方授權盤點

本節是 2026-12-07 的盤點紀錄，逐模組的現行版本、授權與版權行以 [`THIRD_PARTY_NOTICES.md`](../THIRD_PARTY_NOTICES.md) 為準，素材來源與授權總覽見 [`ASSETS_AND_LICENSES.md`](ASSETS_AND_LICENSES.md)。9.3 的生成檔授權例證仍有效，上述文件引用而不複製。

日期：2026-12-07。方法：`go list -m` 取得模組目錄後讀各模組的 `LICENSE` 檔，`go list -deps`（`CGO_ENABLED=0`，三個目標平台）取得實際連結的模組，再對 `modernc.org/libc`、`modernc.org/sqlite`、`golang.org/x/net/publicsuffix` 的生成檔檔頭做來源核對。本節是工程盤點，不是法律意見；專案 `LICENSE` 為 MIT，發布二進位前應由維護者再審一次。

### 9.1 連結範圍

- 現行 `cmd/sideeye` 連結 `go.mod` 列出的 19 個模組（2026-12-08 以 `go list -deps` 重驗：darwin/arm64 18 個、windows/amd64 18 個、linux/amd64 16 個，聯集 19）。9.2 的 18 個是桌寵 GUI 納入前的探針盤點，之後新增 `BurntSushi/toml`。
- 這 18 個第三方模組當時由 `internal/spike/uiprobe` 引入；GUI 實作後已由 `cmd/sideeye` 的正式程式連結，現況見上一點。
- `golang.org/x/net/publicsuffix` 只出現在 `windows/amd64` 的建置依賴圖，`darwin/arm64` 與 `linux/amd64` 沒有；2026-12-08 重驗，它在依賴圖中但沒有留存於 windows/amd64 成品（見 `THIRD_PARTY_NOTICES.md` 第 5.5 節）。

### 9.2 模組本身的授權（各模組根目錄 `LICENSE`）

| 授權 | 模組 |
|---|---|
| MIT | `BurntSushi/toml`（授權檔為 `COPYING`）、`egoist/mygo`、`Cyenoch/mygoui`、`Cyenoch/mygoicons`、`dustin/go-humanize`、`mattn/go-isatty`、`ncruces/go-strftime` |
| Apache-2.0 | `ebitengine/purego` |
| BSD-3-Clause | `google/uuid`、`remyoudompheng/bigfft`、`golang.org/x/image`、`golang.org/x/sys`、`golang.org/x/text`、`modernc.org/libc`、`modernc.org/mathutil`、`modernc.org/memory`、`modernc.org/sqlite`、`golang.org/x/net`（僅 Windows 目標的依賴圖會帶入，用於 `publicsuffix`） |
| Unlicense 或 BSD | `go-text/typesetting` |

以上為 2026-12-07 探針盤點的 18 個第三方模組，加上後來新增的 `BurntSushi/toml` 共 19 個（依平台各自連結 16 至 18 個，聯集 19，2026-12-08 依 `go list -deps` 重驗）。`hashicorp/golang-lru`（MPL-2.0）只在 module graph 內，沒有連結進任何目標平台的二進位。`mygoui` 與 `mygoicons` 另附 `licenses/` 目錄，內含 Lucide 等第三方圖示與設計素材的授權與聲明，分發時要一併附上。

### 9.3 生成檔與嵌入資料中的其他授權

`modernc.org/libc` 與 `modernc.org/sqlite` 的 BSD-3 授權涵蓋它們自己的程式碼。兩者的 Go 原始檔有一部分是把 C 標頭與 SQLite 轉譯成 Go 的生成檔，檔頭保留了原始 C 檔的授權文字，依平台選入：

| 來源 | 授權 | 例證 |
|---|---|---|
| GCC 編譯器標頭（例如 `stddef.h`、`stdarg.h`） | GPL-3.0-or-later，附 GCC Runtime Library Exception 3.1 | libc `limits/limits_darwin_arm64.go` 約第 178 至 192 行、`pthread/pthread_windows_amd64.go` 約第 637 行；sqlite `lib/sqlite_g_00000000000c0000.go` 約第 85755 行 |
| glibc 標頭（Linux 目標） | LGPL-2.1-or-later | libc `sys/types/types_linux_amd64.go` 約第 87 行 |
| Apple 系統標頭（macOS 目標） | Apple Public Source License 1.1 或 2.0 | libc `limits/limits_darwin_arm64.go` 約第 205 行起（2.0）；sqlite `lib/sqlite_g_0000000000000003.go` 約第 68106 行（1.1） |
| Ebitengine 的 Kage 著色器編譯器（`egoist/mygo/internal/shader`，三個平台都選入） | Apache-2.0；該子套件有自己的 `LICENSE`，且保留 Ebitengine 的版權聲明 | `doc.go` 說明它是 `github.com/hajimehoshi/ebiten` 的 `internal/shader` 與 `internal/shaderir`（指定提交 16f18b0）分支，供 mygo 編譯自己的著色器 |
| Public Suffix List 嵌入資料（僅出現在 Windows 目標的建置依賴圖；2026-12-08 實測 windows/amd64 成品沒有該套件符號，也沒有其三個嵌入資料檔的內容，即未連結、未留存） | MPL-2.0 | `golang.org/x/net/publicsuffix/table.go` 檔頭註明由 publicsuffix.org 清單的指定版本生成 |

說明：

- GCC Runtime Library Exception 3.1 允許在符合其條件下，把含有這類標頭生成內容的作品以任意授權分發。GCC 的說明與條件以 FSF 公布的例外文字為準，是否滿足由維護者確認。
- LGPL-2.1 與 APSL 的條款要求保留版權與授權聲明，並對該部分的修改與取得原始碼有義務，分發二進位時要把這些來源與文字納入第三方聲明。
- MPL-2.0 為檔案級 copyleft：對該清單資料本身的修改要以 MPL 提供，不影響其他程式碼的授權。
- SQLite 通知檔內出現的 AGPL 字樣來自引用的 MPL 文字。審查掃描實際選入的原始檔與嵌入資料，未發現 AGPL 實作標記。
- 上表列的是已確認的例證，不保證涵蓋所有生成檔。各平台選入的檔案不同，維護者發布前應對實際發布的平台各跑一次授權掃描。

### 9.4 分發時要做的事

- 發布二進位時附第三方授權聲明，至少涵蓋：各模組的 `LICENSE`、`purego` 的 Apache-2.0、`mygoui` 的 `licenses/` 目錄、`mygo/internal/shader` 子套件的 Apache-2.0 `LICENSE` 與保留的 Ebitengine 版權聲明、`modernc.org/sqlite` 的 `LICENSE-SQLITE` 與 `LICENSE-3RD-PARTY.md`、`modernc.org/libc` 的 `LICENSE-3RD-PARTY.md`，以及 9.3 的 GPL 例外、LGPL、APSL 與 MPL 來源。
- 專案自己的 `LICENSE` 已確定為 MIT；MIT 與上述依賴沒有已知的授權相容性阻塞，9.3 的生成檔聲明屬分發義務，與專案授權選擇無關。
- 升版依賴（尤其 libc、sqlite、x/net）時重跑本節盤點。

## 10. Bitmap 與 GPU 貼圖的生命週期（mygo v0.11.1，閱讀原始碼，未實機量測記憶體）

桌寵的 PNG 差分走 `ui.NewBitmap` 與 `Painter.ImageRegion`。M2 實機看到 Sprite 模式比向量模式高約 9 至 15 MB，依下列機制判斷成因與對策：

- `NewBitmap(img)` 把圖轉成 `scene.Image`（RGBA 拷貝），不持有 `img`，只留一個指向它的弱引用。沒有 `Destroy` 或 `Close`。
- `Bitmap.ReleasePixels()` 丟掉 CPU 側像素（含縮小用的 mip 層級），GPU 貼圖保留；之後需要像素（貼圖遺失或 CPU renderer）時從來源圖重新轉換，此時 Bitmap 會改為持有來源圖。文件要求「畫過之後」在主執行緒呼叫，所以 `internal/gui` 在第二次繪製時呼叫。
- `ImageRegion` 在縮小顯示（512 畫到 160 DIP）時會建立縮小層級（`smaller(shrink)`），每個 Bitmap 因此還有額外的 CPU 拷貝，`ReleasePixels` 一併處理。
- Metal renderer（`internal/gpu/metal`）以圖的 ID 快取貼圖（`images map[uint64]*texture`）。釋放時機是 `sweep`：每 120 幀掃一次，超過 240 幀沒被畫的才釋放；視窗閒置或被遮蔽一段時間後 `trim` 會釋放全部。貼圖不跟著 Bitmap 被 GC 回收。
- 結論：丟掉 Bitmap 只釋放 CPU 側；GPU 貼圖要等 sweep 或 trim。所以 SideEye 的做法是限制「同時存在」的差分張數（最多 2 張，由 `SpriteRenderer` 與 `bitmaps.prune` 共同保證），並且不在啟動時把 6 張全部轉成 Bitmap。待機退避後幀數變少，sweep 的牆鐘時間會拉長，貼圖存量仍受上述上限約束。
- 待實測：修復後 Sprite 模式的 `phys_footprint`、切過四種 mood 後的峰值，以及 sweep 實際釋放的延遲。

## 11. 視窗定位會不會被夾回工作區（mygo v0.11.1，閱讀原始碼，未實機驗證）

桌寵改貼完整螢幕邊界 `Bounds` 的最底緣（見 `docs/DESIGN_SYSTEM.md`），前提是 mygo 不會把帶明確座標的視窗悄悄夾回 `WorkArea`（macOS 的 `WorkArea` 已扣掉 Dock）。讀到的結果：

- `window_state.go` 的 `restoreWindowState` 用 `platform.FitWindow` 與 `displayOf` 依 `WorkArea` 夾緊，但只在 `w.stateKey != ""` 時呼叫（`window.go` 的 `NewWindow` 內 `if w.stateKey != "" { restoreWindowState(...) } else { w.restoreDevWindow(...) }`）。SideEye 兩個視窗都沒設 `StateKey`，不經過這段。
- `window_state_dev.go` 的 `restoreDevWindow` 第一行就排除 `w.panel`，兩個視窗都是 `Panel: true`，也不經過。
- `overFlyout` 與 `fit_content.go` 的 `fitWorkArea` 只服務 flyout 與依內容縮放的視窗，SideEye 不用。
- `internal/darwin/window.go` 的 `SetBounds` 直接呼叫 `setFrame:display:`；`internal/darwin` 裡沒有 `constrainFrameRect`。拖曳路徑的 `belowMenuBar` 只在 mygo 自己的視窗拖曳裡用，SideEye 沒有啟用視窗拖曳。
- 實機推翻上一條推測（有頭實機，1920x1080、底部 Dock 74，`main` 於 d4d61c6）：桌寵最低像素止於 y=1005，`bottom_gap_px = 74`。原因在 `internal/darwin/window.go`：`create()` 建 `MyGoPanel` 時一律帶 `styleTitled`（約 L208），沒有覆寫 `constrainFrameRect:toScreen:`（L2573 的 `MyGoPanel` 只覆寫 key／main 與 `orderWindow:relativeTo:`），所以 `SetBounds` 與排上螢幕時，AppKit 把帶 Titled 的視窗夾回 `NSScreen.visibleFrame`（Dock 之上），蓋掉 `PrimaryDisplay().Bounds` 算出的貼底座標。無框（`Frameless`）只是隱藏標題列，樣式位元仍在。
- 做法（`internal/gui/panel*.go`）：視窗建立後、第一次排上螢幕前，用 `Window.NativeHandle()`（macOS 為 `NSWindow*`）以 `purego/objc` 送純標量 selector：`styleMask` 拿掉 Titled（保留 `NonactivatingPanel`），接著重設 `setOpaque:`／`setBackgroundColor:`／`setHasShadow:`，`setLevel:` 設為 25（`NSStatusWindowLevel`，高於 `NSDockWindowLevel` 20），最後用 mygo 自己的 `SetBounds` 重新落位。不送 `setFrame:display:` 或 `constrainFrameRect:toScreen:`，也不用 `purego.NewCallback` 回傳 `NSRect`：NSRect 為 32 位元組 struct，amd64 要走 `objc_msgSend_stret`，這些 rect 一律交給 mygo 已處理好的 `SetBounds`。`styleMask`（NSUInteger）、`setLevel:`（NSInteger）與 `BOOL`／`id` 引數在 arm64 與 amd64 都是一般暫存器。
- 為何不會被 mygo 蓋回：`setLevel:` 只在 `create()`、`SetAlwaysOnTop` 與 popover 的 `applyLevel()` 出現，`Show`／`ShowInactive`／`SetBounds` 都不經過；SideEye 不呼叫 `SetAlwaysOnTop`。`setStyleMask:` 只有 `setStyle(bit, on)` 在用，只切 Resizable、Minimizable、Closable，不會把 Titled 加回去。`MyGoPanel` 的 `canBecomeKeyWindow` 覆寫為 true，卡片拿鍵盤不依賴 Titled；`NonactivatingPanel` 位元保留。`followPointer` 與輸入區域用 `contentRectForFrameRect:`：Frameless 的 Titled 視窗內容視圖已鋪滿整個視窗（`FullSizeContentView`），拿掉 Titled 後該矩形等於視窗外框，兩者的換算不變。
- 卡片仍帶 Titled，只把 level 設為 26（高於桌寵）：它的底緣在桌寵視窗底緣上方 `cardBottomGap`、完整落在工作區內，被夾回 `visibleFrame` 也不移位；level 若低於桌寵，Hide 後 ShowInactive 重新排到最前的桌寵會蓋住卡片。
- 待有頭實機實拍（尚未實測）：`bottom_gap_px == 0`；拿掉 Titled 後點桌寵不搶終端機鍵盤焦點；卡片展開收合與關閉後焦點歸還；桌寵右下角在 Dock 之上；`setStyleMask:` 後透明與無陰影屬性是否保留（程式已重設，但沒看到實機畫面前不當成事實）。
- Lv.2 以上升級時的彈跳動畫（`bounceAmp` 16 畫布單位，約 5 DIP）會讓角色短暫離地，這是設計行為；靜止與呼吸時腳底錨在畫布最底列，零縫隙。
