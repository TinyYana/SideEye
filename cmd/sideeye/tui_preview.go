package main

import (
	"fmt"
	"io"
	"io/fs"

	"github.com/TinyYana/SideEye/assets"
	"github.com/TinyYana/SideEye/internal/tui"
)

func tuiPreviewCmd(args []string, stdout, stderr io.Writer) int {
	fsFlags := newFlagSet("tui-preview")
	pose := fsFlags.String("pose", "", "姿態：idle_open|idle_blink|talk_open|side_eye|curious|smug")
	mood := fsFlags.String("mood", "", "狀態：calm|side_eye|curious|alert")
	all := fsFlags.Bool("all", false, "一次預覽全部 6 種姿態")
	charDir := fsFlags.String("character", "", "自訂角色包目錄（預設使用內建預設角色）")
	if err := fsFlags.Parse(args); err != nil {
		fmt.Fprintf(stderr, "sideeye tui-preview: %v\n", err)
		return 2
	}

	var (
		pack *tui.Pack
		err  error
	)
	if *charDir != "" {
		pack, err = tui.LoadDir(*charDir)
	} else {
		var sub fs.FS
		sub, err = fs.Sub(assets.Characters, "characters/default")
		if err == nil {
			pack, err = tui.LoadFS(sub, "tui.json")
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "sideeye tui-preview: %v\n", err)
		return 2
	}

	if *all {
		for _, name := range tui.RequiredPoses {
			rendered, err := pack.RenderANSI(name)
			if err != nil {
				fmt.Fprintf(stderr, "sideeye tui-preview: %v\n", err)
				return 2
			}
			fmt.Fprintf(stdout, "=== %s ===\n%s\n", name, rendered)
		}
		return 0
	}

	var rendered string
	switch {
	case *pose != "":
		rendered, err = pack.RenderANSI(*pose)
	case *mood != "":
		rendered, err = pack.RenderMoodANSI(*mood)
	default:
		rendered, err = pack.RenderANSI("idle_open")
	}
	if err != nil {
		fmt.Fprintf(stderr, "sideeye tui-preview: %v\n", err)
		return 2
	}
	_, _ = io.WriteString(stdout, rendered)
	return 0
}
