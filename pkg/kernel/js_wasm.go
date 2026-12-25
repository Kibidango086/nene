//go:build js && wasm

package kernel

import (
	"syscall/js"
)

// RegisterJS exposes the kernel API on window.neneOS. Every method returns
// an object {ok: true, data: ...} or {ok: false, error: "..."}.
func RegisterJS(k *Kernel) {
	okVal := func(data any) any {
		return map[string]any{"ok": true, "data": data}
	}
	errVal := func(err error) any {
		return map[string]any{"ok": false, "error": err.Error()}
	}
	api := map[string]any{}
	register := func(name string, fn func(args []js.Value) any) {
		api[name] = js.FuncOf(func(this js.Value, args []js.Value) any {
			defer func() {
				if r := recover(); r != nil {
					// handled below by closure result; re-panic would crash wasm
				}
			}()
			return fn(args)
		})
	}
	str := func(args []js.Value, i int) string {
		if i < len(args) && args[i].Type() == js.TypeString {
			return args[i].String()
		}
		return ""
	}
	num := func(args []js.Value, i, def int) int {
		if i < len(args) && args[i].Type() == js.TypeNumber {
			return args[i].Int()
		}
		return def
	}

	register("info", func(args []js.Value) any {
		s, err := k.OSInfoJSON()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("config", func(args []js.Value) any {
		s, err := k.ConfigJSON()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("saveConfig", func(args []js.Value) any {
		if err := k.SaveConfigJSON(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("send", func(args []js.Value) any {
		if err := k.SendMessage(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("command", func(args []js.Value) any {
		if err := k.Command(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("chatState", func(args []js.Value) any {
		s, err := k.ChatStateJSON()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("sessions", func(args []js.Value) any {
		s, err := k.SessionsJSON()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("archiveSession", func(args []js.Value) any {
		if err := k.ArchiveSession(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("unarchiveSession", func(args []js.Value) any {
		if err := k.UnarchiveSession(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("resetTelegramContext", func(args []js.Value) any {
		if err := k.ResetTelegramContext(); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("newSession", func(args []js.Value) any {
		if err := k.NewSession(); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("resume", func(args []js.Value) any {
		if err := k.ResumeSession(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("memoryStats", func(args []js.Value) any {
		s, err := k.MemoryStatsJSON()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("memoryList", func(args []js.Value) any {
		s, err := k.MemoryListJSON(num(args, 0, 50))
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("memorySearch", func(args []js.Value) any {
		s, err := k.MemorySearchJSON(str(args, 0), num(args, 1, 10))
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("memoryArchive", func(args []js.Value) any {
		s, err := k.MemoryArchiveJSON(num(args, 0, 50))
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("memoryAdd", func(args []js.Value) any {
		if err := k.MemoryAdd(str(args, 0), str(args, 1)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("memoryForget", func(args []js.Value) any {
		if err := k.MemoryForget(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("memoryRestore", func(args []js.Value) any {
		if err := k.MemoryRestore(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("memorySleep", func(args []js.Value) any {
		s, err := k.MemorySleepJSON()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("memoryFiles", func(args []js.Value) any {
		s, err := k.MemoryFilesJSON()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("filesList", func(args []js.Value) any {
		s, err := k.FilesListJSON(str(args, 0))
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("fileRead", func(args []js.Value) any {
		s, err := k.FileRead(str(args, 0))
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("fileWrite", func(args []js.Value) any {
		if err := k.FileWrite(str(args, 0), str(args, 1)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("fileDelete", func(args []js.Value) any {
		if err := k.FileDelete(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("fileRename", func(args []js.Value) any {
		if err := k.FileRename(str(args, 0), str(args, 1)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("fileMkdir", func(args []js.Value) any {
		if err := k.FileMkdir(str(args, 0)); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("logs", func(args []js.Value) any {
		s, err := k.LogsJSON()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("exportChat", func(args []js.Value) any {
		s, err := k.ExportChat()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("modelCatalog", func(args []js.Value) any {
		return okVal(k.ModelCatalog())
	})
	register("telegramStatus", func(args []js.Value) any {
		s, err := k.TelegramStatusJSON()
		if err != nil {
			return errVal(err)
		}
		return okVal(s)
	})
	register("factoryReset", func(args []js.Value) any {
		if err := k.FactoryReset(); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})
	register("restart", func(args []js.Value) any {
		if err := k.RestartRuntime(); err != nil {
			return errVal(err)
		}
		return okVal(nil)
	})

	js.Global().Set("neneOS", js.ValueOf(api))
}
