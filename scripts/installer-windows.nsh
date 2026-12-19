!macro customInstall
  Push $0
  DetailPrint "Installing Orca helpers for the current user..."
  ClearErrors
  ExecWait '"$INSTDIR\gorcad-payload\gorcad.exe" --install-orca-helpers' $0
  IfErrors gorca_helpers_launch_failed
  StrCmp $0 0 gorca_helpers_done
  DetailPrint "Orca helper installation exited with code $0. GOrca will retry when started."
  Goto gorca_helpers_done

gorca_helpers_launch_failed:
  DetailPrint "Could not run the Orca helper installer. GOrca will retry when started."
  ClearErrors

gorca_helpers_done:
  Pop $0
!macroend
