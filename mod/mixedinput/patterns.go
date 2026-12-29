package mixedinput

import "github.com/Alia5/EnshroudedMixedInput/pattern"

const (
	noChangeJumpRelOffset   = 13 // 77 rel8
	noChangeJumpEnd         = 14
	imageBaseLeaDispOffset  = 17 // 4C 8D 15 rel32
	imageBaseLeaEnd         = 21
	jumpTableDispOffset     = 27 // 45 8B 84 82 disp32
	keyboardMouseCaseOffset = 37 // 80 39 00
	jumpTableFirstEventType = 1  // lea eax, [r9-1]
	jumpTableEntrySize      = 4

	actionEnabledDispOffset = 13 // 80 B9 disp32 00
	evaluateCallRelOffset   = 32 // E8 rel32
	evaluateCallEnd         = 36
	activeStoreDispOffset   = 38 // 88 86 disp32

	cursorVisibilityOverlayModeJumpOffset = 15  // 75 rel8 (overlay/UI cursor request branch)
	cursorVisibilityWorldModeJumpOffset   = 88  // 75 rel8 (in-game menu/inventory branch)
	cursorVisibilityMenuModeJumpOffset    = 157 // 75 rel8 (out-of-game main menu branch)
	cursorVisibilitySetCallRelOffset      = 173 // E8 rel32 (call window->setMouseCursorVisible)
	cursorVisibilitySetCallEnd            = 177

	dispatchInputSetUiGamepadModeRelOffset = 64 // E8 rel32 (call ui->setGamepadMode)
	dispatchInputSetUiGamepadModeEnd       = 68

	setMouseCursorVisibleApplyCallOffset    = 0x75 // E8 opcode
	setMouseCursorVisibleApplyCallRelOffset = 0x76 // E8 rel32 (call applyWindowParams)
	setMouseCursorVisibleApplyCallEnd       = 0x7a
	windowParamsCursorIconOffset            = 0x28
	windowParamsCursorIconMask              = 0x80 // bit 7 = cursor icon field

	mouseMoveCursorCheckDispOffset = 12 // disp32 of cmp [r14+0xa8], bl
)

// void updateInputModeFromEvent(actions, const event *)
// actions[0] is the keen::InputMode, event+0x0c the input event type.
//
//	44 0F B6 4A 0C        movzx r9d, byte ptr [rdx+0Ch]
//	41 8D 41 FF           lea   eax, [r9-1]
//	83 F8 0F              cmp   eax, 0Fh
//	77 rel8               ja    no change
//	4C 8D 15 rel32        lea   r10, image base
//	48 98                 cdqe
//	45 8B 84 82 disp32    mov   r8d, [r10+rax*4+jump table]
//	4D 03 C2              add   r8, r10
//	41 FF E0              jmp   r8
//	80 39 00              cmp   byte ptr [rcx], KeyboardMouse   ; KeyDown..MouseDoubleClick
//	74 rel8               jz    no change
//	FE 81 disp32          inc   byte ptr [rcx+mode change count]
//	C6 01 00              mov   byte ptr [rcx], KeyboardMouse
//	C3                    ret

var UpdateInputModeFromEventPattern = pattern.MustParse(
	"44 0F B6 4A 0C 41 8D 41 FF 83 F8 0F 77 ?? 4C 8D 15 ?? ?? ?? ?? 48 98 45 8B 84 82 ?? ?? ?? ?? " +
		"4D 03 C2 41 FF E0 80 39 00 74 ?? FE 81 ?? ?? ?? ?? C6 01 00 C3")

// void updateGameplayAction(action, InputMode mode, uint32 keyboardMouseModifiers, uint32 gamepadModifiers,
// uint8 index, int64 time)
//
//	88 54 24 10           mov   [rsp+10h], dl
//	53 56 57              push  rbx, rsi, rdi
//	48 83 EC 30           sub   rsp, 30h
//	80 B9 disp32 00       cmp   byte ptr [rcx+enabled], 0
//	41 8B F9              mov   edi, r9d
//	41 8B D8              mov   ebx, r8d
//	48 8B F1              mov   rsi, rcx
//	0F 84                 jz    return

var UpdateGameplayActionPattern = pattern.MustParse(
	"88 54 24 10 53 56 57 48 83 EC 30 80 B9 ?? ?? ?? ?? 00 41 8B F9 41 8B D8 48 8B F1 0F 84")

// updateGameplayAction tail: active state from the half the mode selects.
// rsi = action, the keyboard mouse half at action+0; r12 = gamepad half; rbx = time.
//
//	88 86 disp32          mov   [rsi+previously active], al
//	85 D2                 test  edx, edx                  ; mode
//	74 rel8               jz    keyboard mouse half
//	83 FA 01              cmp   edx, Gamepad
//	75 rel8               jnz   skip
//	49 8B CC              mov   rcx, r12
//	EB rel8               jmp   evaluate
//	48 8B CE              mov   rcx, rsi
//	0F B6 54 24 disp8     movzx edx, index
//	4C 8B C3              mov   r8, rbx
//	E8 rel32              call  evaluateGameplayActionHalf(half, index, time)
//	88 86 disp32          mov   [rsi+active], al

var UpdateGameplayActionActiveStorePattern = pattern.MustParse(
	"88 86 ?? ?? ?? ?? 85 D2 74 ?? 83 FA 01 75 ?? 49 8B CC EB ?? 48 8B CE 0F B6 54 24 ?? 4C 8B C3 " +
		"E8 ?? ?? ?? ?? 88 86 ?? ?? ?? ??")

// void addDirectionalActionInput(float *input, actions, uint8 action, bool primary, int64 dt)
// Callers: computeCameraActionInput (CameraLeft..CameraDown), computeMovementInput (MovementLeft..MovementDown).
//
//	48 89 5C 24 08        mov   [rsp+8], rbx
//	48 89 6C 24 10        mov   [rsp+10h], rbp
//	48 89 74 24 18        mov   [rsp+18h], rsi
//	57                    push  rdi
//	48 83 EC 20           sub   rsp, 20h
//	48 8B DA              mov   rbx, rdx
//	41 0F B6 F0           movzx esi, r8b
//	48 8B F9              mov   rdi, rcx
//	40 0F B6 D6           movzx edx, sil
//	48 8B CB              mov   rcx, rbx
//	41 0F B6 E9           movzx ebp, r9b
//	E8 rel32              call  isGameplayActionActive(actions, action)
//	84 C0                 test  al, al
//	0F 84 rel32           jz    return
//	44 0F B6 C5           movzx r8d, bpl
//	40 0F B6 D6           movzx edx, sil
//	48 8B CB              mov   rcx, rbx
//	E8 rel32              call  getGameplayActionBinding(actions, action, primary)   ; InputMode half
//	4C 8B 4C 24 disp8     mov   r9, dt
//	45 33 C0              xor   r8d, r8d
//	40 0F B6 D6           movzx edx, sil
//	48 8B C8              mov   rcx, rax
//	48 8B D8              mov   rbx, rax
//	E8                    call  getBindingAxisValue

var AddDirectionalActionInputPattern = pattern.MustParse(
	"48 89 5C 24 08 48 89 6C 24 10 48 89 74 24 18 57 48 83 EC 20 48 8B DA 41 0F B6 F0 48 8B F9 " +
		"40 0F B6 D6 48 8B CB 41 0F B6 E9 E8 ?? ?? ?? ?? 84 C0 0F 84 ?? ?? ?? ?? 44 0F B6 C5 40 0F B6 D6 " +
		"48 8B CB E8 ?? ?? ?? ?? 4C 8B 4C 24 ?? 45 33 C0 40 0F B6 D6 48 8B C8 48 8B D8 E8")

// Main-loop cursor visibility decision before window->setMouseCursorVisible(dl).
// Each of the three branches (UI cursor request, in-game menus/inventory, and out-of-game menu)
// checks getInputMode() == KeyboardMouse (0) via test al, al; jne rel8 (75 rel8) at offsets
// +15, +88, and +157.
var UpdateCursorVisibilityPattern = pattern.MustParse(
	"48 8B 0F 48 85 C9 74 ?? E8 ?? ?? ?? ?? 84 C0 75 ?? " +
		"48 8B 8E ?? ?? ?? ?? 48 85 C9 74 ?? E8 ?? ?? ?? ?? 84 C0 74 ?? B2 01 EB ?? " +
		"48 8B 86 ?? ?? ?? ?? 48 85 C0 74 ?? 38 58 ?? 74 ?? " +
		"48 8B B8 ?? ?? ?? ?? 48 85 FF 74 ?? 48 8B 8F ?? ?? ?? ?? " +
		"E8 ?? ?? ?? ?? 0F B6 C8 84 C0 75 ?? " +
		"48 39 9F ?? ?? ?? ?? 75 ?? B2 01 EB ?? " +
		"0F B6 8F ?? ?? ?? ?? E8 ?? ?? ?? ?? 84 C0 75 ?? " +
		"0F B6 8F ?? ?? ?? ?? E8 ?? ?? ?? ?? 84 C0 74 ?? B2 01 EB ?? " +
		"48 8B 0F 48 85 C9 74 ?? E8 ?? ?? ?? ?? 0F B6 C8 84 C0 75 ?? B2 01 EB ?? " +
		"32 D2 48 8B 8E ?? ?? ?? ?? E8")

// Input event dispatcher that updates InputMode and forwards the gamepad flag to UI.
var DispatchInputEventPattern = pattern.MustParse(
	"48 89 5C 24 08 57 48 83 EC 20 48 8B D9 48 8B FA " +
		"48 8B 89 ?? ?? ?? ?? 48 85 C9 74 ?? " +
		"E8 ?? ?? ?? ?? " +
		"48 8B 8B ?? ?? ?? ?? " +
		"E8 ?? ?? ?? ?? " +
		"48 8B 8B ?? ?? ?? ?? " +
		"3C 01 88 83 ?? ?? ?? ?? 0F 94 C2 " +
		"E8 ?? ?? ?? ??")

// Inventory item grabbing/drag-and-drop animation layer (doItemGrabbingLayer).
var DoItemGrabbingLayerPattern = pattern.MustParse(
	"40 55 53 57 41 57 " +
		"48 8D AC 24 ?? ?? ?? ?? " +
		"48 81 EC ?? ?? ?? ?? " +
		"48 8B F9 " +
		"48 8D 99 ?? ?? ?? ?? " +
		"48 8B 0D ?? ?? ?? ?? " +
		"4C 8B FA " +
		"E8 ?? ?? ?? ?? " +
		"84 C0 75 05 66 C7 03 00 01")

// WM_MOUSEMOVE check that snaps the cursor back and swallows the event while the cursor icon (+0xa8) is hidden.
// Patching +0xa8 -> +0xa9 (cursorLockMode) and jne (0x75) -> je (0x74) keeps cursor locking in 3D gameplay while
// allowing WM_MOUSEMOVE to emit MouseMove events in menus even when the cursor icon is visually hidden.
var MouseMoveHiddenCursorCheckPattern = pattern.MustParse(
	"41 38 9E ?? ?? ?? ?? 74 ?? " +
		"41 38 9E ?? ?? ?? ?? 75 ?? " +
		"41 38 9E ?? ?? ?? ?? 74 ?? " +
		"85 C9 79 ?? 8B CB EB ?? " +
		"41 8B 86 ?? ?? ?? ?? 3B C8 0F 4F C8")

// World map rendering and interaction (doWorldMap).
var DoWorldMapPattern = pattern.MustParse(
	"48 8B C4 55 53 56 57 41 54 41 55 41 56 41 57 " +
		"48 8D A8 ?? ?? ?? ?? " +
		"48 81 EC ?? ?? ?? ?? " +
		"0F 29 70 A8 33 F6 0F 29 78 98 48 8B D9 " +
		"44 0F 29 40 88 44 0F 29 88 ?? ?? ?? ?? 44 0F 29 90 ?? ?? ?? ??")

// Skill tree rendering and interaction (doSkillTree).
var DoSkillTreePattern = pattern.MustParse(
	"48 8B C4 89 50 10 89 48 08 55 56 57 41 54 41 55 41 56 41 57 " +
		"48 8D A8 ?? ?? ?? ?? " +
		"48 81 EC ?? ?? ?? ?? " +
		"0F 29 70 A8 45 33 FF 0F 29 78 98 " +
		"48 8B 05 ?? ?? ?? ?? " +
		"4C 8B 80 ?? ?? ?? ?? 49 8B 00")
