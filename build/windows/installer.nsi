; One installer for PCs with either kind of processor. It installs for the user
; who runs it, and never asks for an administrator.

Unicode true
ManifestDPIAware true
RequestExecutionLevel user
SetCompressor /SOLID lzma
AllowSkipFiles off

!include LogicLib.nsh
!include WinVer.nsh
!include x64.nsh
!include FileFunc.nsh

!define UNINSTALL "Software\Microsoft\Windows\CurrentVersion\Uninstall\Strongroom"
!define WEBVIEW "Software\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

Name Strongroom
OutFile "..\..\bin\Strongroom-${VERSION}-setup.exe"
InstallDir "$LOCALAPPDATA\Programs\Strongroom"
InstallDirRegKey HKCU "${UNINSTALL}" InstallLocation
BrandingText " "
SetFont "Segoe UI" 9

VIProductVersion "${VERSION}.0"
VIAddVersionKey ProductName Strongroom
VIAddVersionKey ProductVersion "${VERSION}"
VIAddVersionKey FileVersion "${VERSION}"
VIAddVersionKey FileDescription "Strongroom Setup"
VIAddVersionKey CompanyName "Strongroom contributors"
VIAddVersionKey LegalCopyright "MIT License"

!define MUI_ICON icon.ico
!define MUI_UNICON icon.ico
!define MUI_WELCOMEFINISHPAGE_BITMAP installer.bmp
!define MUI_WELCOMEPAGE_TITLE "Install Strongroom ${VERSION}"
!define MUI_WELCOMEPAGE_TEXT "Strongroom is a desktop app for Azure Key Vault.$\r$\n$\r$\nIt will be installed for you only, in$\r$\n$INSTDIR"
!define MUI_FINISHPAGE_TITLE "Strongroom is installed"
!define MUI_FINISHPAGE_TEXT "You find it in the Start menu. To remove it, go to Installed apps in the Settings of Windows."
!define MUI_FINISHPAGE_RUN "$INSTDIR\strongroom.exe"
!define MUI_FINISHPAGE_RUN_TEXT "Start Strongroom"
!define MUI_UNCONFIRMPAGE_TEXT_TOP "This removes Strongroom, its settings, and what it has stored of your sign-in. It changes nothing in Azure."

!include MUI2.nsh
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE English

!macro deleteProgram
  Delete "$INSTDIR\strongroom.exe"
!macroend

; Puts a new file in the place of the old one, or else leaves the old one alone.
!macro replace file
  System::Call 'kernel32::MoveFileExW(w "$INSTDIR\${file}.new", w "$INSTDIR\${file}", i 1) i .r0'
  ${If} $0 = 0
    SetErrors
  ${EndIf}
!macroend

; What Strongroom starts this with when it installs a new version by itself: it
; is about to quit then, and /RESTART has it start again.
Var update
Var restart

!macro readParameters
  ${GetParameters} $0
  ClearErrors
  ${GetOptions} $0 /UPDATE $1
  ${IfNot} ${Errors}
    StrCpy $update 60 ; how often to try, twice in a second
  ${EndIf}
  ClearErrors
  ${GetOptions} $0 /RESTART $1
  ${IfNot} ${Errors}
    StrCpy $restart yes
  ${EndIf}
!macroend

!macro startAgain
  ${If} $restart == yes
    Exec '"$INSTDIR\strongroom.exe"'
  ${EndIf}
!macroend

; Windows does not let go of a program that runs.
!macro whenClosed attempt
  ${Do}
    ClearErrors
    !insertmacro ${attempt}
    ${IfNot} ${Errors}
      ${Break}
    ${EndIf}
    ${If} $update > 0
      IntOp $update $update - 1
      Sleep 500
      ${Continue}
    ${EndIf}
    ${If} ${Cmd} 'MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "Strongroom is still open. Close it and try again." /SD IDCANCEL IDCANCEL'
      Abort "Strongroom is still open. Nothing has changed."
    ${EndIf}
  ${Loop}
!macroend

!macro deleteNewFiles
  Delete "$INSTDIR\strongroom.exe.new"
  Delete "$INSTDIR\LICENSE.txt.new"
  Delete "$INSTDIR\THIRD-PARTY-NOTICES.txt.new"
  Delete "$INSTDIR\uninstall.exe.new"
!macroend

; Also comes after Abort.
Function .onInstFailed
  !insertmacro deleteNewFiles
  SetOutPath $TEMP ; nobody can delete the folder that they are in
  RMDir $INSTDIR ; only if nothing is in it
  !insertmacro startAgain ; the version that is still there
FunctionEnd

Function .onInit
  !insertmacro readParameters
  ${IfNot} ${AtLeastWin10}
  ${OrIfNot} ${IsNativeAMD64}
  ${AndIfNot} ${IsNativeARM64}
    MessageBox MB_ICONSTOP "Strongroom needs a 64-bit Windows 10 or newer." /SD IDOK
    Abort
  ${EndIf}
FunctionEnd

Section
  ; What the window shows its page with. Windows 11 and most of Windows 10 have it.
  ReadRegStr $0 HKLM "${WEBVIEW}" pv
  ${If} $0 == ""
  ${OrIf} $0 == 0.0.0.0
    ReadRegStr $0 HKCU "${WEBVIEW}" pv
  ${EndIf}
  ${If} $0 == ""
  ${OrIf} $0 == 0.0.0.0
    DetailPrint "Installing WebView2 from Microsoft. This can take some minutes."
    InitPluginsDir
    File "/oname=$PLUGINSDIR\webview2.exe" "..\..\bin\MicrosoftEdgeWebview2Setup.exe"
    ClearErrors
    ExecWait '"$PLUGINSDIR\webview2.exe" /silent /install' $0
    ${If} ${Errors}
    ${OrIf} $0 <> 0
      MessageBox MB_ICONSTOP "Strongroom needs WebView2 from Microsoft, which could not be installed ($0). Are you online?" /SD IDOK
      Abort "WebView2 could not be installed. Nothing has changed."
    ${EndIf}
  ${EndIf}

  ; All of it first, next to what is there. If the disk is full, or a virus
  ; scanner objects, people keep the version that they have.
  SetOutPath $INSTDIR
  ${If} ${IsNativeARM64}
    File /oname=strongroom.exe.new "..\..\bin\strongroom-arm64.exe"
  ${Else}
    File /oname=strongroom.exe.new "..\..\bin\strongroom-amd64.exe"
  ${EndIf}
  File /oname=LICENSE.txt.new "..\..\LICENSE"
  File /oname=THIRD-PARTY-NOTICES.txt.new "..\..\bin\THIRD-PARTY-NOTICES.txt"
  ClearErrors
  WriteUninstaller "$INSTDIR\uninstall.exe.new"
  ${If} ${Errors}
    Abort "Is the disk full? Nothing has changed."
  ${EndIf}
  !insertmacro whenClosed "replace strongroom.exe"
  !insertmacro replace LICENSE.txt
  !insertmacro replace THIRD-PARTY-NOTICES.txt
  !insertmacro replace uninstall.exe
  !insertmacro deleteNewFiles ; if somebody reads the license right now
  CreateShortcut "$SMPROGRAMS\Strongroom.lnk" "$INSTDIR\strongroom.exe"

  WriteRegStr HKCU "${UNINSTALL}" DisplayName Strongroom
  WriteRegStr HKCU "${UNINSTALL}" DisplayVersion "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL}" DisplayIcon "$INSTDIR\strongroom.exe"
  WriteRegStr HKCU "${UNINSTALL}" Publisher "Strongroom contributors"
  WriteRegStr HKCU "${UNINSTALL}" URLInfoAbout "https://github.com/IstvanCsVarga/strongroom"
  WriteRegStr HKCU "${UNINSTALL}" InstallLocation $INSTDIR
  WriteRegStr HKCU "${UNINSTALL}" UninstallString '"$INSTDIR\uninstall.exe"'
  WriteRegStr HKCU "${UNINSTALL}" QuietUninstallString '"$INSTDIR\uninstall.exe" /S'
  WriteRegDWORD HKCU "${UNINSTALL}" NoModify 1
  WriteRegDWORD HKCU "${UNINSTALL}" NoRepair 1
  ${GetSize} $INSTDIR /S=0K $0 $1 $2
  WriteRegDWORD HKCU "${UNINSTALL}" EstimatedSize $0
  !insertmacro startAgain
SectionEnd

; Deletes by name, because the folder may hold something else.
Section Uninstall
  !insertmacro whenClosed deleteProgram
  Delete "$INSTDIR\LICENSE.txt"
  Delete "$INSTDIR\THIRD-PARTY-NOTICES.txt"
  Delete "$INSTDIR\uninstall.exe"
  RMDir $INSTDIR
  ; Windows reads a new link now and then, and Delete gives up without a word
  ; on a file that somebody has open.
  ${For} $0 1 20
    Delete "$SMPROGRAMS\Strongroom.lnk"
    ${IfNot} ${FileExists} "$SMPROGRAMS\Strongroom.lnk"
      ${Break}
    ${EndIf}
    Sleep 500
  ${Next}

  ; The tokens, next to those of other programs.
  Delete "$LOCALAPPDATA\.IdentityService\strongroom"
  Delete "$LOCALAPPDATA\.IdentityService\strongroom.lockfile"
  Delete "$LOCALAPPDATA\.IdentityService\strongroom.cae"
  Delete "$LOCALAPPDATA\.IdentityService\strongroom.cae.lockfile"
  RMDir "$LOCALAPPDATA\.IdentityService"
  RMDir /r "$APPDATA\Strongroom"
  ; WebView2 takes a moment to end after the app.
  ${For} $0 1 20
    RMDir /r "$LOCALAPPDATA\Strongroom"
    ${IfNot} ${FileExists} "$LOCALAPPDATA\Strongroom\*.*"
      ${Break}
    ${EndIf}
    Sleep 500
  ${Next}

  DeleteRegKey HKCU "${UNINSTALL}"
SectionEnd
