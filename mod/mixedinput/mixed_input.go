package mixedinput

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/Alia5/EnshroudedMixedInput/game"
	"github.com/Alia5/EnshroudedMixedInput/hook"
	"github.com/Alia5/EnshroudedMixedInput/keen"
	"github.com/Alia5/EnshroudedMixedInput/log"
)

const (
	name                  = "mixed_input"
	menuCursorIdleTimeout = 1500 * time.Millisecond
)

var (
	ErrJumpTableBaseDisagrees                 = errors.New("updateInputModeFromEvent jump table is not relative to the image base")
	ErrMouseEventCaseDisagrees                = errors.New("updateInputModeFromEvent mouse event case does not lead to the KeyboardMouse store")
	ErrActiveStoreOutsideUpdateGameplayAction = errors.New("active state store is not in updateGameplayAction")
	ErrApplyWindowParamsCallNotFound          = errors.New("applyWindowParams call not found in setMouseCursorVisible")
)

var cursorVisibilityModeJumpOffsets = [3]uintptr{
	cursorVisibilityOverlayModeJumpOffset,
	cursorVisibilityWorldModeJumpOffset,
	cursorVisibilityMenuModeJumpOffset,
}

// MixedInput leaves the input mode unchanged on mouse input. In Gamepad mode the keyboard mouse
// bindings count alongside the gamepad ones, and menus/UI dynamically enable cursor visibility and
// mouse drag-and-drop interactions when mouse events arrive.
type MixedInput struct {
	log        *log.TraceLogger
	installErr error

	mouseEventsKeepInputModePatch   hook.CodePatch
	cursorVisibilityPatches         [3]hook.CodePatch
	mouseMoveUnlockedPatch          hook.CodePatch
	updateInputModeFromEventDetour  hook.Detour
	setMouseCursorVisibleDetour     hook.Detour
	applyWindowParamsDetour         hook.Detour
	setUiGamepadModeDetour          hook.Detour
	doItemGrabbingLayerDetour       hook.Detour
	doWorldMapDetour                hook.Detour
	doSkillTreeDetour               hook.Detour
	updateGameplayActionDetour      hook.Detour
	addDirectionalActionInputDetour hook.Detour

	evaluateGameplayActionHalf uintptr
	actionEnabledOffset        uintptr
	actionActiveOffset         uintptr

	currentInputMode     atomic.Uint32
	menuWantsCursor      atomic.Bool
	wantMenuCursor       atomic.Bool
	uiPtr                atomic.Uintptr
	mouseUiOverrideDepth atomic.Int32
	lastMouseEventNano   atomic.Int64
	mouseButtonsDown     atomic.Int32
}

func New() *MixedInput {
	return &MixedInput{
		log: log.TraceLoggerWith("mod", name),
	}
}

func (*MixedInput) Name() string {
	return name
}

func (m *MixedInput) Install() error {
	m.installErr = m.install()

	return m.installErr
}

func (m *MixedInput) Installed() (bool, error) {
	for i := range m.cursorVisibilityPatches {
		if !m.cursorVisibilityPatches[i].Installed() {
			return false, m.installErr
		}
	}

	return m.mouseEventsKeepInputModePatch.Installed() &&
		m.mouseMoveUnlockedPatch.Installed() &&
		m.updateInputModeFromEventDetour.Installed() &&
		m.setMouseCursorVisibleDetour.Installed() &&
		m.applyWindowParamsDetour.Installed() &&
		m.setUiGamepadModeDetour.Installed() &&
		m.doItemGrabbingLayerDetour.Installed() &&
		m.doWorldMapDetour.Installed() &&
		m.doSkillTreeDetour.Installed() &&
		m.updateGameplayActionDetour.Installed() &&
		m.addDirectionalActionInputDetour.Installed(), m.installErr
}

func (m *MixedInput) Remove() error {
	err := errors.Join(
		m.addDirectionalActionInputDetour.Restore(),
		m.updateGameplayActionDetour.Restore(),
		m.doSkillTreeDetour.Restore(),
		m.doWorldMapDetour.Restore(),
		m.doItemGrabbingLayerDetour.Restore(),
		m.setUiGamepadModeDetour.Restore(),
		m.applyWindowParamsDetour.Restore(),
		m.setMouseCursorVisibleDetour.Restore(),
		m.updateInputModeFromEventDetour.Restore(),
		m.mouseMoveUnlockedPatch.Restore(),
		m.restoreCursorVisibilityPatches(),
		m.mouseEventsKeepInputModePatch.Restore(),
	)

	m.uiPtr.Store(0)
	m.currentInputMode.Store(0)
	m.menuWantsCursor.Store(false)
	m.wantMenuCursor.Store(false)
	m.mouseUiOverrideDepth.Store(0)
	m.lastMouseEventNano.Store(0)
	m.mouseButtonsDown.Store(0)

	return err
}

func (m *MixedInput) restoreCursorVisibilityPatches() error {
	var errs [len(m.cursorVisibilityPatches)]error
	for i := range m.cursorVisibilityPatches {
		errs[i] = m.cursorVisibilityPatches[i].Restore()
	}

	return errors.Join(errs[:]...)
}

func (m *MixedInput) install() error {
	module, image, err := game.Module()
	if err != nil {
		return err
	}

	updateInputModeFromEvent, err := hook.FindUniquePattern(module, image, UpdateInputModeFromEventPattern)
	if err != nil {
		return fmt.Errorf("updateInputModeFromEvent: %w", err)
	}

	updateCursorVisibility, err := hook.FindUniquePattern(module, image, UpdateCursorVisibilityPattern)
	if err != nil {
		return fmt.Errorf("updateCursorVisibility: %w", err)
	}

	dispatchInputEvent, err := hook.FindUniquePattern(module, image, DispatchInputEventPattern)
	if err != nil {
		return fmt.Errorf("dispatchInputEvent: %w", err)
	}

	doItemGrabbingLayer, err := hook.FindUniquePattern(module, image, DoItemGrabbingLayerPattern)
	if err != nil {
		return fmt.Errorf("doItemGrabbingLayer: %w", err)
	}

	doWorldMap, err := hook.FindUniquePattern(module, image, DoWorldMapPattern)
	if err != nil {
		return fmt.Errorf("doWorldMap: %w", err)
	}

	doSkillTree, err := hook.FindUniquePattern(module, image, DoSkillTreePattern)
	if err != nil {
		return fmt.Errorf("doSkillTree: %w", err)
	}

	mouseMoveCheck, err := hook.FindUniquePattern(module, image, MouseMoveHiddenCursorCheckPattern)
	if err != nil {
		return fmt.Errorf("mouseMoveHiddenCursorCheck: %w", err)
	}

	mouseEventEntries, noChangeEntries, err := mouseEventJumpTableEntries(module, image, updateInputModeFromEvent)
	if err != nil {
		return err
	}

	updateGameplayAction, err := hook.FindUniquePattern(module, image, UpdateGameplayActionPattern)
	if err != nil {
		return fmt.Errorf("updateGameplayAction: %w", err)
	}

	activeStore, err := hook.FindUniquePattern(module, image, UpdateGameplayActionActiveStorePattern)
	if err != nil {
		return fmt.Errorf("updateGameplayAction active state store: %w", err)
	}

	activeStoreFunction, err := hook.FunctionStart(module, image, activeStore)
	if err != nil {
		return fmt.Errorf("updateGameplayAction active state store: %w", err)
	}

	if activeStoreFunction != updateGameplayAction {
		return fmt.Errorf("%w: store at %#x, function at %#x", ErrActiveStoreOutsideUpdateGameplayAction, activeStore, updateGameplayAction)
	}

	addDirectionalActionInput, err := hook.FindUniquePattern(module, image, AddDirectionalActionInputPattern)
	if err != nil {
		return fmt.Errorf("addDirectionalActionInput: %w", err)
	}

	m.evaluateGameplayActionHalf = activeStore + evaluateCallEnd +
		uintptr(int32(binary.LittleEndian.Uint32(image[activeStore-module+evaluateCallRelOffset:])))
	m.actionEnabledOffset = uintptr(binary.LittleEndian.Uint32(image[updateGameplayAction-module+actionEnabledDispOffset:]))
	m.actionActiveOffset = uintptr(binary.LittleEndian.Uint32(image[activeStore-module+activeStoreDispOffset:]))

	setMouseCursorVisible := updateCursorVisibility + cursorVisibilitySetCallEnd +
		uintptr(int32(binary.LittleEndian.Uint32(image[updateCursorVisibility-module+cursorVisibilitySetCallRelOffset:])))
	if setMouseCursorVisible < module || setMouseCursorVisible-module+setMouseCursorVisibleApplyCallEnd > uintptr(len(image)) ||
		image[setMouseCursorVisible-module+setMouseCursorVisibleApplyCallOffset] != 0xE8 {
		return fmt.Errorf("%w: at %#x", ErrApplyWindowParamsCallNotFound, setMouseCursorVisible)
	}

	applyWindowParams := setMouseCursorVisible + setMouseCursorVisibleApplyCallEnd +
		uintptr(int32(binary.LittleEndian.Uint32(image[setMouseCursorVisible-module+setMouseCursorVisibleApplyCallRelOffset:])))
	if applyWindowParams < module || applyWindowParams >= module+uintptr(len(image)) {
		return fmt.Errorf("%w: target %#x outside module", ErrApplyWindowParamsCallNotFound, applyWindowParams)
	}

	setUiGamepadMode := dispatchInputEvent + dispatchInputSetUiGamepadModeEnd +
		uintptr(int32(binary.LittleEndian.Uint32(image[dispatchInputEvent-module+dispatchInputSetUiGamepadModeRelOffset:])))

	mouseMovePatchBytes := make([]byte, 5)
	cursorIconDisp := binary.LittleEndian.Uint32(image[mouseMoveCheck-module+mouseMoveCursorCheckDispOffset:])
	binary.LittleEndian.PutUint32(mouseMovePatchBytes, cursorIconDisp+1)
	mouseMovePatchBytes[4] = 0x74 // jne (0x75) -> je (0x74)

	err = m.mouseEventsKeepInputModePatch.Apply(mouseEventEntries, noChangeEntries)
	if err != nil {
		return fmt.Errorf("updateInputModeFromEvent jump table: %w", err)
	}

	nop2 := []byte{0x90, 0x90}
	for i, offset := range cursorVisibilityModeJumpOffsets {
		err = m.cursorVisibilityPatches[i].Apply(updateCursorVisibility+offset, nop2)
		if err != nil {
			return errors.Join(fmt.Errorf("updateCursorVisibility patch %d: %w", i, err),
				m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
		}
	}

	err = m.mouseMoveUnlockedPatch.Apply(mouseMoveCheck+mouseMoveCursorCheckDispOffset, mouseMovePatchBytes)
	if err != nil {
		return errors.Join(fmt.Errorf("mouseMoveUnlockedPatch: %w", err),
			m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	err = m.updateInputModeFromEventDetour.Apply(updateInputModeFromEvent, syscall.NewCallback(m.updateInputModeFromEvent))
	if err != nil {
		return errors.Join(fmt.Errorf("updateInputModeFromEvent detour: %w", err),
			m.mouseMoveUnlockedPatch.Restore(), m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	err = m.setMouseCursorVisibleDetour.Apply(setMouseCursorVisible, syscall.NewCallback(m.setMouseCursorVisible))
	if err != nil {
		return errors.Join(fmt.Errorf("setMouseCursorVisible detour: %w", err),
			m.updateInputModeFromEventDetour.Restore(), m.mouseMoveUnlockedPatch.Restore(),
			m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	err = m.applyWindowParamsDetour.Apply(applyWindowParams, syscall.NewCallback(m.applyWindowParams))
	if err != nil {
		return errors.Join(fmt.Errorf("applyWindowParams detour: %w", err),
			m.setMouseCursorVisibleDetour.Restore(), m.updateInputModeFromEventDetour.Restore(),
			m.mouseMoveUnlockedPatch.Restore(), m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	err = m.setUiGamepadModeDetour.Apply(setUiGamepadMode, syscall.NewCallback(m.setUiGamepadMode))
	if err != nil {
		return errors.Join(fmt.Errorf("setUiGamepadMode detour: %w", err),
			m.applyWindowParamsDetour.Restore(), m.setMouseCursorVisibleDetour.Restore(),
			m.updateInputModeFromEventDetour.Restore(), m.mouseMoveUnlockedPatch.Restore(),
			m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	err = m.doItemGrabbingLayerDetour.Apply(doItemGrabbingLayer, syscall.NewCallback(m.doItemGrabbingLayer))
	if err != nil {
		return errors.Join(fmt.Errorf("doItemGrabbingLayer detour: %w", err),
			m.setUiGamepadModeDetour.Restore(), m.applyWindowParamsDetour.Restore(),
			m.setMouseCursorVisibleDetour.Restore(), m.updateInputModeFromEventDetour.Restore(),
			m.mouseMoveUnlockedPatch.Restore(), m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	err = m.doWorldMapDetour.Apply(doWorldMap, syscall.NewCallback(m.doWorldMap))
	if err != nil {
		return errors.Join(fmt.Errorf("doWorldMap detour: %w", err),
			m.doItemGrabbingLayerDetour.Restore(), m.setUiGamepadModeDetour.Restore(), m.applyWindowParamsDetour.Restore(),
			m.setMouseCursorVisibleDetour.Restore(), m.updateInputModeFromEventDetour.Restore(),
			m.mouseMoveUnlockedPatch.Restore(), m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	err = m.doSkillTreeDetour.Apply(doSkillTree, syscall.NewCallback(m.doSkillTree))
	if err != nil {
		return errors.Join(fmt.Errorf("doSkillTree detour: %w", err),
			m.doWorldMapDetour.Restore(), m.doItemGrabbingLayerDetour.Restore(),
			m.setUiGamepadModeDetour.Restore(), m.applyWindowParamsDetour.Restore(),
			m.setMouseCursorVisibleDetour.Restore(), m.updateInputModeFromEventDetour.Restore(),
			m.mouseMoveUnlockedPatch.Restore(), m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	err = m.updateGameplayActionDetour.Apply(updateGameplayAction, syscall.NewCallback(m.updateGameplayAction))
	if err != nil {
		return errors.Join(fmt.Errorf("updateGameplayAction: %w", err),
			m.doSkillTreeDetour.Restore(), m.doWorldMapDetour.Restore(),
			m.doItemGrabbingLayerDetour.Restore(), m.setUiGamepadModeDetour.Restore(),
			m.applyWindowParamsDetour.Restore(), m.setMouseCursorVisibleDetour.Restore(),
			m.updateInputModeFromEventDetour.Restore(), m.mouseMoveUnlockedPatch.Restore(),
			m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	err = m.addDirectionalActionInputDetour.Apply(addDirectionalActionInput, syscall.NewCallback(m.addDirectionalActionInput))
	if err != nil {
		return errors.Join(fmt.Errorf("addDirectionalActionInput: %w", err),
			m.updateGameplayActionDetour.Restore(), m.doSkillTreeDetour.Restore(), m.doWorldMapDetour.Restore(),
			m.doItemGrabbingLayerDetour.Restore(), m.setUiGamepadModeDetour.Restore(),
			m.applyWindowParamsDetour.Restore(), m.setMouseCursorVisibleDetour.Restore(),
			m.updateInputModeFromEventDetour.Restore(), m.mouseMoveUnlockedPatch.Restore(),
			m.restoreCursorVisibilityPatches(), m.mouseEventsKeepInputModePatch.Restore())
	}

	m.log.Debug("hooked input mode and gameplay action evaluation",
		"updateInputModeFromEvent", fmt.Sprintf("%#x", updateInputModeFromEvent),
		"updateCursorVisibility", fmt.Sprintf("%#x", updateCursorVisibility),
		"mouseMoveCheck", fmt.Sprintf("%#x", mouseMoveCheck),
		"setMouseCursorVisible", fmt.Sprintf("%#x", setMouseCursorVisible),
		"applyWindowParams", fmt.Sprintf("%#x", applyWindowParams),
		"setUiGamepadMode", fmt.Sprintf("%#x", setUiGamepadMode),
		"doItemGrabbingLayer", fmt.Sprintf("%#x", doItemGrabbingLayer),
		"doWorldMap", fmt.Sprintf("%#x", doWorldMap),
		"doSkillTree", fmt.Sprintf("%#x", doSkillTree),
		"mouseEventEntries", fmt.Sprintf("%#x", mouseEventEntries),
		"updateGameplayAction", fmt.Sprintf("%#x", updateGameplayAction),
		"evaluateGameplayActionHalf", fmt.Sprintf("%#x", m.evaluateGameplayActionHalf),
		"actionEnabledOffset", fmt.Sprintf("%#x", m.actionEnabledOffset),
		"actionActiveOffset", fmt.Sprintf("%#x", m.actionActiveOffset),
		"addDirectionalActionInput", fmt.Sprintf("%#x", addDirectionalActionInput))

	return nil
}

// mouseEventJumpTableEntries returns the address of the MouseDown..MouseDoubleClick jump table entries
// and their replacement, all pointing at the no change case.
func mouseEventJumpTableEntries(module uintptr, image []byte, updateInputModeFromEvent uintptr) (uintptr, []byte, error) {
	function := updateInputModeFromEvent - module

	imageBase := updateInputModeFromEvent + imageBaseLeaEnd +
		uintptr(int32(binary.LittleEndian.Uint32(image[function+imageBaseLeaDispOffset:])))
	if imageBase != module {
		return 0, nil, fmt.Errorf("%w: %#x, module at %#x", ErrJumpTableBaseDisagrees, imageBase, module)
	}

	noChangeCase := function + noChangeJumpEnd + uintptr(int8(image[function+noChangeJumpRelOffset]))
	keyboardMouseCase := function + keyboardMouseCaseOffset

	jumpTable := uintptr(binary.LittleEndian.Uint32(image[function+jumpTableDispOffset:]))
	first := jumpTable + uintptr(keen.InputEventTypeMouseDown-jumpTableFirstEventType)*jumpTableEntrySize
	count := int(keen.InputEventTypeMouseDoubleClick-keen.InputEventTypeMouseDown) + 1

	for i := range count {
		entry := uintptr(binary.LittleEndian.Uint32(image[first+uintptr(i)*jumpTableEntrySize:]))
		if entry != keyboardMouseCase {
			return 0, nil, fmt.Errorf("%w: event type %d leads to %#x, KeyboardMouse store at %#x",
				ErrMouseEventCaseDisagrees, keen.InputEventTypeMouseDown+keen.InputEventType(i), module+entry, module+keyboardMouseCase)
		}
	}

	return module + first, bytes.Repeat(binary.LittleEndian.AppendUint32(nil, uint32(noChangeCase)), count), nil
}

// In Gamepad mode the keyboard mouse half also counts towards the action's active state.
func (m *MixedInput) updateGameplayAction(action, mode, keyboardMouseModifiers, gamepadModifiers, index, time uintptr) uintptr {
	m.updateGameplayActionDetour.CallOriginal(action, mode, keyboardMouseModifiers, gamepadModifiers, index, time)

	if keen.InputMode(mode) != keen.InputModeGamepad || *(*byte)(unsafe.Pointer(action + m.actionEnabledOffset)) == 0 {
		return 0
	}

	keyboardMouseActive, _, _ := syscall.SyscallN(m.evaluateGameplayActionHalf, action, index, time)
	if byte(keyboardMouseActive) != 0 {
		*(*byte)(unsafe.Pointer(action + m.actionActiveOffset)) = 1
	}

	return 0
}

// In Gamepad mode the keyboard mouse binding adds its input after the gamepad one.
func (m *MixedInput) addDirectionalActionInput(input, actions, action, primary, dt uintptr) uintptr {
	result := m.addDirectionalActionInputDetour.CallOriginal(input, actions, action, primary, dt)

	if *(*keen.InputMode)(unsafe.Pointer(actions)) != keen.InputModeGamepad {
		return result
	}

	actionStruct := actions + keen.ActionsHeaderSize + keen.ActionSize*uintptr(byte(action))
	if *(*byte)(unsafe.Pointer(actionStruct + m.actionActiveOffset)) == 0 {
		return result
	}

	binding := actionStruct + keen.ActionKeyboardMouseSecondaryBinding
	if byte(primary) != 0 {
		binding = actionStruct + keen.ActionKeyboardMousePrimaryBinding
	}

	kind := *(*keen.BindingSourceKind)(unsafe.Pointer(binding + keen.BindingSourceKindOffset))
	snapshot := *(*float32)(unsafe.Pointer(binding + keen.BindingSnapshotValueOffset))
	value := bindingAxisValue(keen.GameplayAction(action), kind, snapshot, int64(dt))

	addDirectional((*DirectionalInput)(unsafe.Pointer(input)), directionalSlot(kind), keen.GameplayAction(action), value)

	return result
}

func (m *MixedInput) updateInputModeFromEvent(actions, event uintptr) uintptr {
	m.updateInputModeFromEventDetour.CallOriginal(actions, event)

	if actions != 0 {
		m.currentInputMode.Store(uint32(*(*keen.InputMode)(unsafe.Pointer(actions))))
	}

	if event != 0 {
		eventType := *(*keen.InputEventType)(unsafe.Pointer(event + keen.InputEventTypeOffset))
		if eventType >= keen.InputEventTypeMouseDown && eventType <= keen.InputEventTypeMouseDoubleClick {
			if eventType == keen.InputEventTypeMouseDown {
				m.mouseButtonsDown.Add(1)
			} else if eventType == keen.InputEventTypeMouseUp {
				if m.mouseButtonsDown.Add(-1) < 0 {
					m.mouseButtonsDown.Store(0)
				}
			}

			if m.menuWantsCursor.Load() {
				m.lastMouseEventNano.Store(time.Now().UnixNano())
				m.wantMenuCursor.Store(true)
			}
		} else if isGamepadInputEvent(event, eventType) {
			m.wantMenuCursor.Store(false)
			m.mouseButtonsDown.Store(0)
		}
	}

	return 0
}

func isGamepadInputEvent(event uintptr, eventType keen.InputEventType) bool {
	if eventType < keen.InputEventTypeGamepadFirst || eventType > keen.InputEventTypeGamepadLast ||
		eventType == keen.InputEventTypeGamepadTrigger {
		return false
	}

	if eventType != keen.InputEventTypeGamepadAxis {
		return true
	}

	x := *(*float32)(unsafe.Pointer(event + keen.InputEventStickXOffset))
	y := *(*float32)(unsafe.Pointer(event + keen.InputEventStickYOffset))
	prevX := *(*float32)(unsafe.Pointer(event + keen.InputEventStickPrevXOffset))
	prevY := *(*float32)(unsafe.Pointer(event + keen.InputEventStickPrevYOffset))
	threshold := *(*float32)(unsafe.Pointer(event + keen.InputEventStickThresholdOffset))

	dx := math.Abs(float64(x - prevX))
	dy := math.Abs(float64(y - prevY))

	return math.Max(dx, dy) >= float64(threshold)
}

func (m *MixedInput) setMouseCursorVisible(window, visible uintptr) uintptr {
	if window != 0 {
		wants := byte(visible) != 0
		m.menuWantsCursor.Store(wants)

		if !wants {
			m.wantMenuCursor.Store(false)
			m.mouseButtonsDown.Store(0)
		} else if keen.InputMode(m.currentInputMode.Load()) == keen.InputModeGamepad &&
			m.wantMenuCursor.Load() &&
			m.mouseButtonsDown.Load() == 0 {
			if last := m.lastMouseEventNano.Load(); last != 0 && time.Now().UnixNano()-last >= int64(menuCursorIdleTimeout) {
				m.wantMenuCursor.Store(false)
			}
		}
	}

	return m.setMouseCursorVisibleDetour.CallOriginal(window, visible)
}

func (m *MixedInput) applyWindowParams(osWindow, handle, params, mask uintptr) uintptr {
	hideIcon := params != 0 && (mask&windowParamsCursorIconMask) != 0 &&
		m.menuWantsCursor.Load() &&
		keen.InputMode(m.currentInputMode.Load()) == keen.InputModeGamepad &&
		!m.wantMenuCursor.Load()

	var savedIcon byte
	if hideIcon {
		iconPtr := (*byte)(unsafe.Pointer(params + windowParamsCursorIconOffset))
		savedIcon = *iconPtr
		*iconPtr = 0
	}

	result := m.applyWindowParamsDetour.CallOriginal(osWindow, handle, params, mask)

	if hideIcon {
		*(*byte)(unsafe.Pointer(params + windowParamsCursorIconOffset)) = savedIcon
	}

	return result
}

func (m *MixedInput) setUiGamepadMode(ui, isGamepad uintptr) uintptr {
	result := m.setUiGamepadModeDetour.CallOriginal(ui, isGamepad)

	if ui != 0 {
		m.uiPtr.Store(ui)

		if byte(isGamepad) != 0 {
			m.currentInputMode.Store(uint32(keen.InputModeGamepad))
		} else {
			m.currentInputMode.Store(uint32(keen.InputModeKeyboardMouse))
		}
	}

	return result
}

func (m *MixedInput) withMouseUI(fn func() uintptr) uintptr {
	if m.mouseUiOverrideDepth.Add(1) > 1 {
		defer m.mouseUiOverrideDepth.Add(-1)

		return fn()
	}
	defer m.mouseUiOverrideDepth.Add(-1)

	ui := m.uiPtr.Load()
	override := ui != 0 &&
		m.menuWantsCursor.Load() &&
		m.wantMenuCursor.Load() &&
		keen.InputMode(m.currentInputMode.Load()) == keen.InputModeGamepad

	if override {
		defer func() {
			restoreMode := uintptr(0)
			if keen.InputMode(m.currentInputMode.Load()) == keen.InputModeGamepad {
				restoreMode = 1
			}

			m.setUiGamepadModeDetour.CallOriginal(ui, restoreMode)
		}()

		m.setUiGamepadModeDetour.CallOriginal(ui, 0)
	}

	return fn()
}

func (m *MixedInput) doItemGrabbingLayer(inventoryState, uiView uintptr) uintptr {
	return m.withMouseUI(func() uintptr {
		return m.doItemGrabbingLayerDetour.CallOriginal(inventoryState, uiView)
	})
}

func (m *MixedInput) doWorldMap(mapState uintptr) uintptr {
	return m.withMouseUI(func() uintptr {
		return m.doWorldMapDetour.CallOriginal(mapState)
	})
}

func (m *MixedInput) doSkillTree(arg1, arg2 uintptr) uintptr {
	return m.withMouseUI(func() uintptr {
		return m.doSkillTreeDetour.CallOriginal(arg1, arg2)
	})
}
