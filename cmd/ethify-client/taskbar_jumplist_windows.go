//go:build windows && wailsdesktop

package main

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	ole "github.com/go-ole/go-ole"
)

const splixoAppUserModelID = "org.splixo.desktop"

var (
	shell32DLL                   = syscall.NewLazyDLL("shell32.dll")
	setCurrentProcessAppIDProc   = shell32DLL.NewProc("SetCurrentProcessExplicitAppUserModelID")
	getPropertyStoreFromNameProc = shell32DLL.NewProc("SHGetPropertyStoreFromParsingName")
	ole32DLL                     = syscall.NewLazyDLL("ole32.dll")
	coInitializeExProc           = ole32DLL.NewProc("CoInitializeEx")
	user32DLL                    = syscall.NewLazyDLL("user32.dll")
	enumWindowsProc              = user32DLL.NewProc("EnumWindows")
	getWindowProcessIDProc       = user32DLL.NewProc("GetWindowThreadProcessId")
	isWindowVisibleProc          = user32DLL.NewProc("IsWindowVisible")
	loadImageProc                = user32DLL.NewProc("LoadImageW")
	sendMessageProc              = user32DLL.NewProc("SendMessageW")
	destroyIconProc              = user32DLL.NewProc("DestroyIcon")
	jumpListUpdateMu             sync.Mutex
	windowIconHandles            []uintptr
)

const (
	propVariantTypeLPWSTR = 31
	wmSetIcon             = 0x0080
	iconSmall             = 0
	iconBig               = 1
	imageIcon             = 1
	loadImageFromFile     = 0x0010
)

type propertyKey struct {
	formatID ole.GUID
	property uint32
}

type propVariant struct {
	valueType uint16
	reserved  [3]uint16
	value     uintptr
	padding   [8]byte
}

func setDesktopWindowIcon() error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve Splixo executable for window icon: %w", err)
	}
	iconPath := filepath.Join(filepath.Dir(executable), "icon.ico")
	path, err := syscall.UTF16PtrFromString(iconPath)
	if err != nil {
		return fmt.Errorf("encode Splixo icon path: %w", err)
	}
	for _, proc := range []*syscall.LazyProc{loadImageProc, sendMessageProc, destroyIconProc} {
		if err := proc.Find(); err != nil {
			return fmt.Errorf("locate Windows icon API: %w", err)
		}
	}

	smallIcon, err := loadTaskbarIcon(path, 16, 16)
	if err != nil {
		return err
	}
	largeIcon, err := loadTaskbarIcon(path, 32, 32)
	if err != nil {
		destroyIconProc.Call(smallIcon)
		return err
	}

	window, err := visibleWindowForProcess(uint32(os.Getpid()))
	if err != nil {
		destroyIconProc.Call(smallIcon)
		destroyIconProc.Call(largeIcon)
		return err
	}
	if window == 0 {
		destroyIconProc.Call(smallIcon)
		destroyIconProc.Call(largeIcon)
		return fmt.Errorf("could not find the Splixo desktop window")
	}

	sendMessageProc.Call(window, wmSetIcon, iconSmall, smallIcon)
	sendMessageProc.Call(window, wmSetIcon, iconBig, largeIcon)
	windowIconHandles = append(windowIconHandles, smallIcon, largeIcon)
	runtime.KeepAlive(path)
	return nil
}

func loadTaskbarIcon(path *uint16, width, height int) (uintptr, error) {
	handle, _, callErr := loadImageProc.Call(
		0,
		uintptr(unsafe.Pointer(path)),
		imageIcon,
		uintptr(width),
		uintptr(height),
		loadImageFromFile,
	)
	if handle == 0 {
		return 0, fmt.Errorf("load Splixo window icon at %dx%d: %v", width, height, callErr)
	}
	return handle, nil
}

func visibleWindowForProcess(processID uint32) (uintptr, error) {
	for _, proc := range []*syscall.LazyProc{enumWindowsProc, getWindowProcessIDProc, isWindowVisibleProc} {
		if err := proc.Find(); err != nil {
			return 0, fmt.Errorf("locate Windows window enumeration API: %w", err)
		}
	}

	var window uintptr
	enumerate := func(candidate, _ uintptr) uintptr {
		var candidateProcessID uint32
		getWindowProcessIDProc.Call(candidate, uintptr(unsafe.Pointer(&candidateProcessID)))
		if candidateProcessID != processID {
			return 1
		}
		visible, _, _ := isWindowVisibleProc.Call(candidate)
		if visible == 0 {
			return 1
		}
		window = candidate
		return 0
	}
	callback := syscall.NewCallback(enumerate)
	enumWindowsProc.Call(callback, 0)
	runtime.KeepAlive(enumerate)
	return window, nil
}

func setSplixoAppUserModelID() error {
	appID, err := syscall.UTF16PtrFromString(splixoAppUserModelID)
	if err != nil {
		return err
	}
	result, _, _ := setCurrentProcessAppIDProc.Call(uintptr(unsafe.Pointer(appID)))
	return checkHRESULT(result, "set process AppUserModelID")
}

func setPinnedTaskbarShortcutAppID() error {
	appData := os.Getenv("APPDATA")
	if appData == "" {
		return nil
	}
	taskbarDir := filepath.Join(appData, "Microsoft", "Internet Explorer", "Quick Launch", "User Pinned", "TaskBar")
	var shortcut string
	for _, name := range []string{"Splixo.lnk", "Ethify.lnk"} {
		candidate := filepath.Join(taskbarDir, name)
		if _, err := os.Stat(candidate); err == nil {
			shortcut = candidate
			break
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("inspect pinned shortcut %q: %w", candidate, err)
		}
	}
	if shortcut == "" {
		return nil
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	result, _, _ := coInitializeExProc.Call(0, uintptr(ole.COINIT_APARTMENTTHREADED))
	if err := checkHRESULT(result, "initialize COM for pinned shortcut"); err != nil {
		return err
	}
	defer ole.CoUninitialize()

	path, err := syscall.UTF16PtrFromString(shortcut)
	if err != nil {
		return err
	}
	storeIID := ole.NewGUID("886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99")
	var store *ole.IUnknown
	result, _, _ = getPropertyStoreFromNameProc.Call(
		uintptr(unsafe.Pointer(path)),
		0,
		2, // GPS_READWRITE
		uintptr(unsafe.Pointer(storeIID)),
		uintptr(unsafe.Pointer(&store)),
	)
	if err := checkHRESULT(result, "open pinned shortcut property store"); err != nil {
		return err
	}
	if store == nil {
		return fmt.Errorf("open pinned shortcut property store returned no interface")
	}
	defer store.Release()

	appIDKey := propertyKey{
		formatID: *ole.NewGUID("9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3"),
		property: 5,
	}
	if err := setPropertyString(store, appIDKey, splixoAppUserModelID); err != nil {
		return fmt.Errorf("set pinned shortcut AppUserModelID: %w", err)
	}
	if err := callCOM(store, 7); err != nil {
		return fmt.Errorf("commit pinned shortcut AppUserModelID: %w", err)
	}
	return nil
}

func startTaskbarJumpList(bridge *DesktopBridge) {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()

		var lastActive *bool
		statusErrorLogged := false
		for {
			active, err := bridge.localRouterActive()
			if err != nil {
				if !statusErrorLogged {
					log.Printf("[Taskbar] Could not read Master Router status: %v", err)
					statusErrorLogged = true
				}
			} else {
				statusErrorLogged = false
				if lastActive == nil || *lastActive != active {
					if err := updateTaskbarJumpList(active); err != nil {
						log.Printf("[Taskbar] Could not update Jump List: %v", err)
					} else {
						current := active
						lastActive = &current
					}
				}
			}

			select {
			case <-bridge.runtimeContext().Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func refreshTaskbarJumpList(routerActive bool) {
	if err := updateTaskbarJumpList(routerActive); err != nil {
		log.Printf("[Taskbar] Could not update Jump List: %v", err)
	}
}

func updateTaskbarJumpList(routerActive bool) error {
	jumpListUpdateMu.Lock()
	defer jumpListUpdateMu.Unlock()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	result, _, _ := coInitializeExProc.Call(0, uintptr(ole.COINIT_APARTMENTTHREADED))
	if err := checkHRESULT(result, "initialize COM"); err != nil {
		return err
	}
	defer ole.CoUninitialize()

	destinationList, err := ole.CreateInstance(
		ole.NewGUID("77F10CF0-3DB5-4966-B520-B7C54FD35ED6"),
		ole.NewGUID("6332DEBF-87B5-4670-90C0-5E57B408A49E"),
	)
	if err != nil {
		return fmt.Errorf("create custom destination list: %w", err)
	}
	defer destinationList.Release()

	appID, err := syscall.UTF16PtrFromString(splixoAppUserModelID)
	if err != nil {
		return err
	}
	if err := callCOM(destinationList, 3, uintptr(unsafe.Pointer(appID))); err != nil {
		return fmt.Errorf("set Jump List AppUserModelID: %w", err)
	}

	var slots uint32
	var removedItems *ole.IUnknown
	objectArrayIID := ole.NewGUID("92CA9DCD-5622-4BBA-A805-5E9F541BD8C9")
	if err := callCOM(destinationList, 4,
		uintptr(unsafe.Pointer(&slots)),
		uintptr(unsafe.Pointer(objectArrayIID)),
		uintptr(unsafe.Pointer(&removedItems)),
	); err != nil {
		return fmt.Errorf("begin Jump List update: %w", err)
	}
	if removedItems != nil {
		defer removedItems.Release()
	}
	committed := false
	defer func() {
		if !committed {
			_ = callCOM(destinationList, 11)
		}
	}()

	collection, err := ole.CreateInstance(
		ole.NewGUID("2D3468C1-36A7-43B6-AC24-D3F02FD9607A"),
		ole.NewGUID("5632B1A4-E38A-400A-928A-D4CD63230295"),
	)
	if err != nil {
		return fmt.Errorf("create task collection: %w", err)
	}
	defer collection.Release()

	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve Splixo executable: %w", err)
	}
	tasks := []struct {
		title       string
		description string
		action      string
	}{
		{routerMenuTitle(routerActive), routerMenuTitle(routerActive), taskbarActionRouterToggle},
	}
	for _, task := range tasks {
		if err := addJumpListTask(collection, executable, task.title, task.description, task.action); err != nil {
			return err
		}
	}

	if err := callCOM(destinationList, 7, uintptr(unsafe.Pointer(collection))); err != nil {
		return fmt.Errorf("add Jump List tasks: %w", err)
	}
	if err := callCOM(destinationList, 8); err != nil {
		return fmt.Errorf("commit Jump List: %w", err)
	}
	committed = true
	return nil
}

func addJumpListTask(collection *ole.IUnknown, executable, title, description, action string) error {
	shellLink, err := ole.CreateInstance(
		ole.NewGUID("00021401-0000-0000-C000-000000000046"),
		ole.NewGUID("000214F9-0000-0000-C000-000000000046"),
	)
	if err != nil {
		return fmt.Errorf("create task link %q: %w", title, err)
	}
	defer shellLink.Release()

	path, err := syscall.UTF16PtrFromString(executable)
	if err != nil {
		return err
	}
	args, err := syscall.UTF16PtrFromString("--taskbar-action=" + action)
	if err != nil {
		return err
	}
	helpText, err := syscall.UTF16PtrFromString(description)
	if err != nil {
		return err
	}
	if err := callCOM(shellLink, 20, uintptr(unsafe.Pointer(path))); err != nil {
		return fmt.Errorf("set task executable %q: %w", title, err)
	}
	if err := callCOM(shellLink, 11, uintptr(unsafe.Pointer(args))); err != nil {
		return fmt.Errorf("set task arguments %q: %w", title, err)
	}
	if err := callCOM(shellLink, 7, uintptr(unsafe.Pointer(helpText))); err != nil {
		return fmt.Errorf("set task description %q: %w", title, err)
	}

	propertyStoreIID := ole.NewGUID("886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99")
	var propertyStore *ole.IUnknown
	if err := shellLink.PutQueryInterface(propertyStoreIID, &propertyStore); err != nil {
		return fmt.Errorf("get task property store %q: %w", title, err)
	}
	defer propertyStore.Release()

	titleKey := propertyKey{
		formatID: *ole.NewGUID("F29F85E0-4FF9-1068-AB91-08002B27B3D9"),
		property: 2,
	}
	if err := setPropertyString(propertyStore, titleKey, title); err != nil {
		return fmt.Errorf("set task title %q: %w", title, err)
	}
	if err := callCOM(propertyStore, 7); err != nil {
		return fmt.Errorf("save task title %q: %w", title, err)
	}
	if err := callCOM(collection, 5, uintptr(unsafe.Pointer(shellLink))); err != nil {
		return fmt.Errorf("add task %q: %w", title, err)
	}
	return nil
}

func setPropertyString(store *ole.IUnknown, key propertyKey, value string) error {
	variant, utf16Value, err := newPropertyStringVariant(value)
	if err != nil {
		return err
	}

	err = callCOM(store, 6,
		uintptr(unsafe.Pointer(&key)),
		uintptr(unsafe.Pointer(&variant)),
	)
	runtime.KeepAlive(utf16Value)
	return err
}

func newPropertyStringVariant(value string) (propVariant, *uint16, error) {
	utf16Value, err := syscall.UTF16PtrFromString(value)
	if err != nil {
		return propVariant{}, nil, err
	}

	return propVariant{
		valueType: propVariantTypeLPWSTR,
		value:     uintptr(unsafe.Pointer(utf16Value)),
	}, utf16Value, nil
}

func callCOM(object *ole.IUnknown, methodIndex uintptr, args ...uintptr) error {
	vtable := *(*unsafe.Pointer)(unsafe.Pointer(object))
	method := *(*uintptr)(unsafe.Add(vtable, methodIndex*unsafe.Sizeof(uintptr(0))))
	callArgs := make([]uintptr, 1, len(args)+1)
	callArgs[0] = uintptr(unsafe.Pointer(object))
	callArgs = append(callArgs, args...)
	result, _, _ := syscall.SyscallN(method, callArgs...)
	runtime.KeepAlive(object)
	return checkHRESULT(result, "call COM method")
}

func checkHRESULT(result uintptr, operation string) error {
	if int32(result) >= 0 {
		return nil
	}
	return fmt.Errorf("%s failed with HRESULT 0x%08X", operation, uint32(result))
}
