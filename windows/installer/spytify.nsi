; The setup file for Windows, beside the zip: Spytify in Program Files, a Start
; menu shortcut, an uninstaller and, when the build has VB-CABLE's package, a
; box for that. scripts/build-windows-setup.sh compiles it with NSIS, which
; runs on Linux.
;
; ffmpeg and Mesa's OpenGL each have a box only when this computer has none
; that Spytify can use, and are left out when it has.
;
; VB-CABLE is another author's driver: its box names it, its files go in as
; they come, signed by their maker, and Windows asks before it installs the
; driver. Its own window stays hidden.
;
; From a command line, /S installs or uninstalls with no window of its own:
; /CABLE=0 leaves VB-CABLE as it is, and /SETTINGS=1 also deletes the
; settings when uninstalling. Windows still asks for the driver. /S /UPDATE=1
; is the app updating itself (internal/update): it waits for the app to close,
; leaves VB-CABLE as it is, and opens the new version.

Unicode true
ManifestDPIAware true
SetCompressor /SOLID lzma
RequestExecutionLevel admin

!include MUI2.nsh
!include LogicLib.nsh
!include FileFunc.nsh
!insertmacro un.GetParameters
!insertmacro un.GetOptions
!include Sections.nsh
!include WinVer.nsh
!include x64.nsh

!define UNINST "Software\Microsoft\Windows\CurrentVersion\Uninstall\Spytify"
!define RENDER "SOFTWARE\Microsoft\Windows\CurrentVersion\MMDevices\Audio\Render"
; The name of the driver behind an output, as Sound settings shows it.
!define DRIVER_NAME "{b3f8fa53-0004-438e-9003-51a46e139bfc},6"

Name "Spytify"
OutFile "${OUT}"
InstallDir "$PROGRAMFILES64\Spytify"
BrandingText "Spytify ${VERSION}"

VIProductVersion "${VERSION4}"
VIAddVersionKey ProductName "Spytify"
VIAddVersionKey CompanyName "Spytify"
VIAddVersionKey FileDescription "Spytify setup"
VIAddVersionKey FileVersion "${VERSION}"
VIAddVersionKey ProductVersion "${VERSION}"
VIAddVersionKey LegalCopyright "MIT License, https://spytify.github.io/spytify/"

!define MUI_ICON "${ICON}"
!define MUI_UNICON "${ICON}"
!define MUI_ABORTWARNING
!define MUI_COMPONENTSPAGE_SMALLDESC
!define MUI_FINISHPAGE_REBOOTLATER_DEFAULT
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_COMPONENTS
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE English

; The uninstaller is made while the setup file compiles: signed then, or not
; at all.
!ifdef SIGN
!uninstfinalize '"${SIGN}" "%1"' = 0
!endif

; Waits until Spytify is closed: a running program's file cannot be written.
; It ends no process itself.
Var update ; 1 with /UPDATE=1
Var waited ; seconds
!macro waitClosed un
Function ${un}waitClosed
  again:
  StrCpy $1 ""
  !insertmacro inUse Spytify.exe
  !insertmacro inUse spytifyd.exe
  !insertmacro inUse spytify-tap.exe
  ${If} $1 != ""
  ${AndIf} $update == "1"
  ${AndIf} $waited < 60
    Sleep 1000
    IntOp $waited $waited + 1
    Goto again
  ${EndIf}
  ${If} $1 != ""
    MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "Spytify is running ($1). Stop the recording, quit Spytify, then press Retry." /SD IDCANCEL IDRETRY again
    SetErrorLevel 1
    Quit
  ${EndIf}
FunctionEnd
!macroend
!macro inUse file
  ${If} ${FileExists} "$INSTDIR\${file}"
    ClearErrors
    FileOpen $0 "$INSTDIR\${file}" a
    ${If} ${Errors}
      StrCpy $1 "${file}"
    ${Else}
      FileClose $0
    ${EndIf}
  ${EndIf}
!macroend
!insertmacro waitClosed ""
!insertmacro waitClosed "un."

!ifdef VBCABLE
; hasCable sets $R0 to 1 when Windows has an active VB-CABLE output, the one
; Spytify looks for (windows/spytify-tap/route.h), else to 0.
!macro hasCable un
Function ${un}hasCable
  StrCpy $R0 0
  StrCpy $R1 0
  ${Do}
    EnumRegKey $R2 HKLM "${RENDER}" $R1
    ${If} $R2 == ""
      ${ExitDo}
    ${EndIf}
    ReadRegDWORD $R3 HKLM "${RENDER}\$R2" DeviceState
    ReadRegStr $R4 HKLM "${RENDER}\$R2\Properties" "${DRIVER_NAME}"
    ${If} $R3 = 1
    ${AndIf} $R4 == "VB-Audio Virtual Cable"
      StrCpy $R0 1
      ${ExitDo}
    ${EndIf}
    IntOp $R1 $R1 + 1
  ${Loop}
FunctionEnd

; waitCable waits up to 10 s for hasCable to say $R5: VB-CABLE's setup does
; not document its exit codes, Windows' own list of outputs says.
Function ${un}waitCable
  StrCpy $1 0
  ${Do}
    Call ${un}hasCable
    ${If} $R0 = $R5
    ${OrIf} $1 >= 10
      ${ExitDo}
    ${EndIf}
    Sleep 1000
    IntOp $1 $1 + 1
  ${Loop}
FunctionEnd
!macroend
!insertmacro hasCable ""
!insertmacro hasCable "un."
!endif

Var ffmpeg ; the computer's own, or empty

!macro ffmpegIn env folder
  ReadEnvStr $1 ${env}
  ${If} $ffmpeg == ""
  ${AndIf} $1 != ""
  ${AndIf} ${FileExists} "$1\${folder}\ffmpeg.exe"
    StrCpy $ffmpeg "$1\${folder}\ffmpeg.exe"
  ${EndIf}
!macroend
; findFFmpeg sets $ffmpeg to the ffmpeg.exe the recorder would find
; (internal/encode's locate): on PATH, then where package managers put it.
; It only looks: running a file found there, as an administrator, is not for
; a setup file. PATH can be longer than NSIS's strings, so Windows reads it.
Function findFFmpeg
  StrCpy $ffmpeg ""
  System::Alloc 65536
  Pop $1
  System::Call 'kernel32::GetEnvironmentVariableW(w "PATH", p r1, i 32768) i.r2'
  ${If} $2 <> 0
    System::Call 'kernel32::SearchPathW(p r1, w "ffmpeg.exe", p 0, i 1024, w .r3, p 0) i.r2'
    ${If} $2 <> 0
      StrCpy $ffmpeg $3
    ${EndIf}
  ${EndIf}
  System::Free $1
  !insertmacro ffmpegIn LOCALAPPDATA "Microsoft\WinGet\Links"
  !insertmacro ffmpegIn ProgramData "chocolatey\bin"
  !insertmacro ffmpegIn USERPROFILE "scoop\shims"
  !insertmacro ffmpegIn ProgramW6432 "ffmpeg\bin"
  !insertmacro ffmpegIn SystemDrive "ffmpeg\bin"
FunctionEnd

; hasOpenGL sets $R0 to 1 when a graphics driver offers a pixel format the
; app's window can use, else to 0: internal/ui/opengl's Check and usable.
Function hasOpenGL
  StrCpy $R0 0
  System::Call 'user32::CreateWindowExW(i 0, w "STATIC", w "", i 0x80000000, i 0, i 0, i 1, i 1, p 0, p 0, p 0, p 0) p.r1'
  System::Call 'user32::GetDC(p r1) p.r2'
  ; A PIXELFORMATDESCRIPTOR: its flags are at 4, its pixel type at 8.
  System::Alloc 40
  Pop $3
  StrCpy $4 1
  ${Do}
    System::Call 'gdi32::DescribePixelFormat(p r2, i r4, i 40, p r3) i.r5'
    ${If} $4 > $5
      ${ExitDo}
    ${EndIf}
    System::Call '*$3(&i2, &i2, i .r6, &i1 .r7)'
    ; Double buffered, in a window, OpenGL.
    IntOp $8 $6 & 0x25
    ${If} $8 = 0x25
    ${AndIf} $7 = 0
      ; Generic and not accelerated is Windows' own OpenGL 1.1.
      IntOp $8 $6 & 0x1040
      ${If} $8 <> 0x40
        StrCpy $R0 1
        ${ExitDo}
      ${EndIf}
    ${EndIf}
    IntOp $4 $4 + 1
  ${Loop}
  System::Free $3
  System::Call 'user32::ReleaseDC(p r1, p r2)'
  System::Call 'user32::DestroyWindow(p r1)'
FunctionEnd

Section "Spytify" secApp
  SectionIn RO
  Call waitClosed
  SetOutPath "$INSTDIR"
  File /r /x "ffmpeg*" /x opengl "${APP}/*"
  WriteUninstaller "$INSTDIR\uninstall.exe"
  CreateShortcut "$SMPROGRAMS\Spytify.lnk" "$INSTDIR\Spytify.exe"
  WriteRegStr HKLM "${UNINST}" DisplayName "Spytify"
  WriteRegStr HKLM "${UNINST}" DisplayVersion "${VERSION}"
  WriteRegStr HKLM "${UNINST}" DisplayIcon "$INSTDIR\Spytify.exe"
  WriteRegStr HKLM "${UNINST}" Publisher "Spytify"
  WriteRegStr HKLM "${UNINST}" URLInfoAbout "https://spytify.github.io/spytify/"
  WriteRegStr HKLM "${UNINST}" InstallLocation "$INSTDIR"
  WriteRegStr HKLM "${UNINST}" UninstallString '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKLM "${UNINST}" QuietUninstallString '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKLM "${UNINST}" NoModify 1
  WriteRegDWORD HKLM "${UNINST}" NoRepair 1
  ${If} $ffmpeg != ""
    DetailPrint "Spytify uses this computer's ffmpeg: $ffmpeg"
  ${EndIf}
SectionEnd

Section "ffmpeg" secFFmpeg
  SetOutPath "$INSTDIR"
  File "${APP}/ffmpeg*"
SectionEnd

Section "OpenGL (Mesa)" secOpenGL
  SetOutPath "$INSTDIR\opengl"
  File /r "${APP}/opengl/*"
  SetOutPath "$INSTDIR"
SectionEnd

Section "-size"
  ${GetSize} "$INSTDIR" "/S=0K" $0 $1 $2
  WriteRegDWORD HKLM "${UNINST}" EstimatedSize $0
SectionEnd

!ifdef VBCABLE
Section "VB-CABLE virtual audio cable" secCable
  Call hasCable
  ${If} $R0 = 1
    DetailPrint "VB-CABLE is already installed: left as it is."
  ${Else}
    DetailPrint "Installing VB-CABLE (donationware, www.vb-cable.com). Windows asks to allow its driver."
    InitPluginsDir
    ; Windows makes a new sound device the default one: the user's own come
    ; back right after.
    nsExec::Exec '"$INSTDIR\spytify-tap.exe" --save-defaults "$PLUGINSDIR\defaults"'
    Pop $0
    ; -i installs, -h hides VB-CABLE's own window.
    ExecWait '"$INSTDIR\vbcable\VBCABLE_Setup_x64.exe" -i -h' $0
    StrCpy $R5 1
    Call waitCable
    nsExec::Exec '"$INSTDIR\spytify-tap.exe" --restore-defaults "$PLUGINSDIR\defaults"'
    Pop $0
    ; The uninstaller ticks VB-CABLE's box when it came with Spytify.
    WriteRegDWORD HKLM "${UNINST}" WithCable 1
    SetRebootFlag true
    ${If} $R0 = 1
      DetailPrint "VB-CABLE is installed. To support its author: www.vb-cable.com"
    ${Else}
      MessageBox MB_OK|MB_ICONINFORMATION "Spytify is installed, but Windows does not show VB-CABLE's output yet.$\r$\n$\r$\nRestart the computer. If it is still missing, install it from www.vb-cable.com." /SD IDOK
    ${EndIf}
  ${EndIf}
SectionEnd
!endif

; Explorer opens the app as the user, where this setup would as an
; administrator.
Function .onInstSuccess
  ${If} $update == "1"
    Exec '"$WINDIR\explorer.exe" "$INSTDIR\Spytify.exe"'
  ${EndIf}
FunctionEnd

LangString descApp ${LANG_ENGLISH} "The app, the recorder and the command line."
; The page shows two lines of these, about 90 letters.
LangString descFFmpeg ${LANG_ENGLISH} "Writes the audio files. This computer has none, and Spytify cannot record without it."
LangString descOpenGL ${LANG_ENGLISH} "Draws the window, which cannot open without it. No graphics driver here offers it."
!ifdef VBCABLE
LangString descCable ${LANG_ENGLISH} "Records at full quality at any volume. By VB-Audio, donationware: www.vb-cable.com"
!endif
!insertmacro MUI_FUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${secApp} $(descApp)
  !insertmacro MUI_DESCRIPTION_TEXT ${secFFmpeg} $(descFFmpeg)
  !insertmacro MUI_DESCRIPTION_TEXT ${secOpenGL} $(descOpenGL)
!ifdef VBCABLE
  !insertmacro MUI_DESCRIPTION_TEXT ${secCable} $(descCable)
!endif
!insertmacro MUI_FUNCTION_DESCRIPTION_END

Function .onInit
  ${IfNot} ${RunningX64}
  ${OrIfNot} ${AtLeastBuild} 19041
    MessageBox MB_OK|MB_ICONSTOP "Spytify needs 64-bit Windows 10 version 2004 or later, or Windows 11." /SD IDOK
    SetErrorLevel 2
    Quit
  ${EndIf}
  SetRegView 64
  SetShellVarContext all
  ${GetParameters} $0
  ClearErrors
  ${GetOptions} $0 "/UPDATE=" $update
  ; Again where it was installed before, unless /D names a folder.
  ReadRegStr $0 HKLM "${UNINST}" InstallLocation
  ${If} $0 != ""
  ${AndIf} $INSTDIR == "$PROGRAMFILES64\Spytify"
    StrCpy $INSTDIR $0
  ${EndIf}
  ; With no name, a section has no box. Those a setup put there before stay
  ; selected, to be brought up to date.
  ${If} ${FileExists} "$INSTDIR\ffmpeg.exe"
    SectionSetText ${secFFmpeg} ""
  ${Else}
    Call findFFmpeg
    ${If} $ffmpeg != ""
      !insertmacro UnselectSection ${secFFmpeg}
      SectionSetText ${secFFmpeg} ""
    ${EndIf}
  ${EndIf}
  ${If} ${FileExists} "$INSTDIR\opengl\opengl32.dll"
    SectionSetText ${secOpenGL} ""
  ${Else}
    Call hasOpenGL
    ${If} $R0 = 1
      !insertmacro UnselectSection ${secOpenGL}
      SectionSetText ${secOpenGL} ""
    ${EndIf}
  ${EndIf}
!ifdef VBCABLE
  ${GetParameters} $0
  ClearErrors
  ${GetOptions} $0 "/CABLE=" $1
  ${If} $1 == "0"
  ${OrIf} $update == "1"
    !insertmacro UnselectSection ${secCable}
  ${EndIf}
  Call hasCable
  ${If} $R0 = 1
    !insertmacro UnselectSection ${secCable}
    !insertmacro SetSectionFlag ${secCable} ${SF_RO}
    SectionSetText ${secCable} "VB-CABLE (already installed)"
  ${ElseIfNot} ${IsNativeAMD64}
    ; Its x64 setup does not install on ARM.
    !insertmacro UnselectSection ${secCable}
    !insertmacro SetSectionFlag ${secCable} ${SF_RO}
    SectionSetText ${secCable} "VB-CABLE (on ARM: www.vb-cable.com)"
  ${EndIf}
!endif
FunctionEnd

; Only the files put there: the folder may hold others. Recordings stay.
Section "un.Spytify" unApp
  SectionIn RO
  Call un.waitClosed
!ifdef VBCABLE
  ; For the next section, once the folder is gone.
  InitPluginsDir
  CreateDirectory "$PLUGINSDIR\vbcable"
  CopyFiles /SILENT "$INSTDIR\vbcable\*.*" "$PLUGINSDIR\vbcable"
!endif
  !include "${FILES}"
  Delete "$INSTDIR\uninstall.exe"
  SetOutPath "$TEMP"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\Spytify.lnk"
  DeleteRegKey HKLM "${UNINST}"
SectionEnd

!ifdef VBCABLE
Section "un.VB-CABLE virtual audio cable" unCable
  Call un.hasCable
  ${If} $R0 = 1
    DetailPrint "Removing VB-CABLE."
    ; -u uninstalls, -h hides VB-CABLE's own window.
    ExecWait '"$PLUGINSDIR\vbcable\VBCABLE_Setup_x64.exe" -u -h' $0
    StrCpy $R5 0
    Call un.waitCable
    SetRebootFlag true
    ${If} $R0 = 1
      MessageBox MB_OK|MB_ICONINFORMATION "Spytify is removed, but VB-CABLE is still there. Restart the computer, then remove it from Windows' installed apps." /SD IDOK
    ${EndIf}
  ${EndIf}
SectionEnd
!endif

; The settings, the list of recorded tracks and the logs, of the user who
; uninstalls.
Section /o "un.My Spytify settings" unSettings
  SetShellVarContext current
  RMDir /r "$APPDATA\spytify"
  RMDir /r "$LOCALAPPDATA\Spytify"
  RMDir /r "$APPDATA\fyne\org.spytify.ui"
  SetShellVarContext all
SectionEnd

LangString descUnApp ${LANG_ENGLISH} "The app and its shortcut. Your recordings stay."
!ifdef VBCABLE
LangString descUnCable ${LANG_ENGLISH} "The driver by VB-Audio. Keep it if another program uses it."
!endif
LangString descUnSettings ${LANG_ENGLISH} "Your settings and logs, for good. Your recordings stay."
!insertmacro MUI_UNFUNCTION_DESCRIPTION_BEGIN
  !insertmacro MUI_DESCRIPTION_TEXT ${unApp} $(descUnApp)
!ifdef VBCABLE
  !insertmacro MUI_DESCRIPTION_TEXT ${unCable} $(descUnCable)
!endif
  !insertmacro MUI_DESCRIPTION_TEXT ${unSettings} $(descUnSettings)
!insertmacro MUI_UNFUNCTION_DESCRIPTION_END

Function un.onInit
  SetRegView 64
  SetShellVarContext all
  ${un.GetParameters} $0
  ClearErrors
  ${un.GetOptions} $0 "/SETTINGS=" $1
  ${If} $1 == "1"
    !insertmacro SelectSection ${unSettings}
  ${EndIf}
!ifdef VBCABLE
  ; Ticked when it came with Spytify; a cable that was there before is the
  ; user's to tick.
  ReadRegDWORD $2 HKLM "${UNINST}" WithCable
  ClearErrors
  ${un.GetOptions} $0 "/CABLE=" $1
  ${If} $2 != 1
  ${OrIf} $1 == "0"
    !insertmacro UnselectSection ${unCable}
  ${EndIf}
  Call un.hasCable
  ${If} $R0 <> 1
    !insertmacro UnselectSection ${unCable}
    !insertmacro SetSectionFlag ${unCable} ${SF_RO}
    SectionSetText ${unCable} "VB-CABLE (not installed)"
  ${EndIf}
!endif
FunctionEnd
