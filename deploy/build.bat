@echo off
rem =============================================================================
rem base-platform-go image build launcher (Windows cmd)
rem Forwards all arguments to build.ps1 (PowerShell is required on Windows).
rem =============================================================================

where powershell >nul 2>nul
if errorlevel 1 (
    echo [ERROR] PowerShell not found in PATH.
    exit /b 1
)

powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0build.ps1" %*
exit /b %ERRORLEVEL%
