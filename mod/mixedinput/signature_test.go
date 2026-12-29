package mixedinput_test

import (
	"testing"

	"github.com/Alia5/EnshroudedMixedInput/hook"
	"github.com/Alia5/EnshroudedMixedInput/mod/mixedinput"
	"github.com/Alia5/EnshroudedMixedInput/pattern"
	"github.com/Alia5/EnshroudedMixedInput/testing/sigtest"
)

func TestSignatures(t *testing.T) {
	sigtest.RunCases(t, []sigtest.Case{
		{
			Name:    "SUCCESS_UpdateInputModeFromEvent",
			Pattern: mixedinput.UpdateInputModeFromEventPattern,
			Err:     nil,
		},
		{
			Name:    "SUCCESS_UpdateGameplayAction",
			Pattern: mixedinput.UpdateGameplayActionPattern,
			Err:     nil,
		},
		{
			Name:    "SUCCESS_UpdateGameplayActionActiveStore",
			Pattern: mixedinput.UpdateGameplayActionActiveStorePattern,
			Err:     nil,
		},
		{
			Name:    "SUCCESS_AddDirectionalActionInput",
			Pattern: mixedinput.AddDirectionalActionInputPattern,
			Err:     nil,
		},
		{
			Name:    "SUCCESS_UpdateCursorVisibility",
			Pattern: mixedinput.UpdateCursorVisibilityPattern,
			Err:     nil,
		},
		{
			Name:    "SUCCESS_DispatchInputEvent",
			Pattern: mixedinput.DispatchInputEventPattern,
			Err:     nil,
		},
		{
			Name:    "SUCCESS_DoItemGrabbingLayer",
			Pattern: mixedinput.DoItemGrabbingLayerPattern,
			Err:     nil,
		},
		{
			Name:    "SUCCESS_MouseMoveHiddenCursorCheck",
			Pattern: mixedinput.MouseMoveHiddenCursorCheckPattern,
			Err:     nil,
		},
		{
			Name:    "SUCCESS_DoWorldMap",
			Pattern: mixedinput.DoWorldMapPattern,
			Err:     nil,
		},
		{
			Name:    "SUCCESS_DoSkillTree",
			Pattern: mixedinput.DoSkillTreePattern,
			Err:     nil,
		},
		{
			Name:    "FAIL_AmbiguousPattern",
			Pattern: pattern.MustParse("48 8B 07"),
			Err:     hook.ErrAmbiguousMatch,
		},
		{
			Name:    "FAIL_UnknownFunctionPattern",
			Pattern: pattern.MustParse("de ad be ef de ad be ef de ad be ef de ad be ef"),
			Err:     hook.ErrPatternNotFound,
		},
	})
}
