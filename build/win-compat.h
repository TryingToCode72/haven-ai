/* Definitions missing from Ubuntu's older mingw-w64 headers (present in the Windows SDK). */
#pragma once
#ifdef _WIN32
#include <windows.h>
#include <processthreadsapi.h>
#ifndef THREAD_POWER_THROTTLING_CURRENT_VERSION
#define THREAD_POWER_THROTTLING_CURRENT_VERSION 1
#define THREAD_POWER_THROTTLING_EXECUTION_SPEED 0x1
typedef struct _THREAD_POWER_THROTTLING_STATE {
  ULONG Version; ULONG ControlMask; ULONG StateMask;
} THREAD_POWER_THROTTLING_STATE;
#define ThreadPowerThrottling ((THREAD_INFORMATION_CLASS)3)
#endif
#endif
