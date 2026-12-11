# SideEye 角色包

SideEye 是陪伴深夜開發工作的原創桌寵。設計採約 2.0–2.2 頭身 Q 版全身坐姿、紫黑短髮、琥珀眼、薄荷色括號髮夾、淡紫連帽外套與紫白薄荷色小運動鞋，坐姿底緣貼齊畫布最底列。原畫由影像生成工具根據角色描述產出，差分和分件沿用同一張全身坐姿原畫，離線修整透明邊緣與五官，重組後匯出六張 PNG。

使用 `sideeye --character assets/characters/default` 可以指定本角色包。可先執行 `bash scripts/verify-character-pack.sh` 檢查檔案和無頭渲染，再在有桌面的機器確認大小、線稿和動作。

## Web 分件

[model.json](keshin/model.json) 是 SideEye 分件契約第 1 版，借鑑 Keshin2D 的 `size`、`layers` 和裁切座標。以左上角為原點，所有位置、尺寸和位移都用原生 512 像素畫布座標。每個 `layers` 項目的 `src` 相對於 `keshin/parts/`，`x`、`y` 放置已裁切的 PNG，`w`、`h` 是圖檔原始尺寸。第三方格式來源見 [THIRD_PARTY_NOTICES.md](../../../THIRD_PARTY_NOTICES.md)。

1. 依 `base` 順序繪製後髮、身體、頭、臉部底色與前髮。先在 512 像素畫布合成，再沿共同的 `motion.pivot` 變形整張圖，保持頸部和肩線接合。各層可單獨檢視，頭、頸與後髮尚無可個別旋轉的遮蔽補圖。
2. 由 `expressions` 取出狀態。Web 的 `idle` 對應 SideEye 的 `calm`。`eyes.left` 與 `eyes.right` 從觀看者方向命名。依序畫眼白、虹膜、眼瞼。在各眼的 `offset` 上加滑鼠視線偏移和微彈，以眼白的 alpha 裁切虹膜。閉眼只需畫該眼的 `lid`。最後畫 `mouth`。
3. `motion` 提供呼吸週期與最大縱向縮放、視線最大位移／平滑時間／反彈上限、眨眼間隔及閉開時長。眨眼期間可向閉眼線收合，閉合時使用 `blink` 的眼部圖層。說話時依週期切換目前嘴型和 `talk.open` 指定的嘴型。
4. 各狀態的 `fallback` 檔名相對於角色包根目錄。重組資源載入失敗時可立即改用這張差分，呼吸和頭部微傾可用整張圖的變形。若沒有眼白遮罩，優先保留差分中的固定視線。

離線驗證涵蓋所有預設表情的像素對齊和裁切。前髮、後髮、頭部與身體的獨立旋轉，以及正式 Web 互動和動效手感，待桌面目視初審和 Web renderer 接線後驗證。

## 來源與授權

本目錄的 6 張差分 PNG、`character.json`、26 張分件、`keshin/model.json` 與 `tui.json` 都是 SideEye 第一方素材，MIT 授權，著作權見根目錄 [`LICENSE`](../../../LICENSE)。`tui.json` 由 `scripts/gen_tui.go` 從 6 張差分離線轉換。來源、產製流程、已查證與未另行記載的項目見 [`docs/ASSETS_AND_LICENSES.md`](../../../docs/ASSETS_AND_LICENSES.md)，第三方聲明見 [`THIRD_PARTY_NOTICES.md`](../../../THIRD_PARTY_NOTICES.md)。
