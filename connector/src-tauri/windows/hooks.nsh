!include "WinVer.nsh"
!macro NSIS_HOOK_PREINSTALL
  ${IfNot} ${AtLeastWin10}
    MessageBox MB_OK|MB_ICONSTOP "TuGantry Connector 需要 Windows 10 或更高版本（64 位）。"
    Abort
  ${EndIf}
!macroend
