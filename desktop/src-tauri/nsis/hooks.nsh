!macro NSIS_HOOK_PREINSTALL
  nsExec::ExecToLog 'taskkill /F /IM mooncast-desktop.exe /T'
  nsExec::ExecToLog 'taskkill /F /IM mpv.exe /T'
  Sleep 500
!macroend

!macro NSIS_HOOK_POSTINSTALL
  nsExec::ExecToLog 'ie4uinit.exe -show'
  System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, i 0, i 0)'
!macroend
