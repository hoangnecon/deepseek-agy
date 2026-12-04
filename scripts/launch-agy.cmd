@echo off
rem Thin convenience wrapper: scripts\launch-agy.cmd == deepseek-agy launch.
rem The API key does not need to be exported when it was stored with `deepseek-agy auth login`.
setlocal

for %%I in ("%~dp0..") do set "ROOT=%%~fI"

rem 1. A binary built in this checkout is the freshest thing to run.
if exist "%ROOT%\deepseek-agy.exe" goto :run_local

rem 2. An installed binary on PATH.
where deepseek-agy >nul 2>&1
if not errorlevel 1 goto :run_path

rem 3. Build straight from source without installing anything.
set "GO_EXE="
where go >nul 2>&1
if not errorlevel 1 set "GO_EXE=go"
if not defined GO_EXE if exist "%ProgramFiles%\Go\bin\go.exe" set "GO_EXE=%ProgramFiles%\Go\bin\go.exe"
if not defined GO_EXE if exist "C:\Program Files\Go\bin\go.exe" set "GO_EXE=C:\Program Files\Go\bin\go.exe"
if defined GO_EXE goto :run_go

echo error: deepseek-agy not found; run '.\scripts\install.ps1' or 'go build -trimpath -o deepseek-agy.exe ./cmd/deepseek-agy' 1>&2
exit /b 1

:run_local
"%ROOT%\deepseek-agy.exe" launch %*
exit /b %ERRORLEVEL%

:run_path
deepseek-agy launch %*
exit /b %ERRORLEVEL%

:run_go
pushd "%ROOT%"
"%GO_EXE%" run ./cmd/deepseek-agy launch %*
set "EXIT_CODE=%ERRORLEVEL%"
popd
exit /b %EXIT_CODE%
