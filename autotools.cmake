# Usage:
#   cmake \
#     -DWORK_DIR=build/autotools \
#     -DPROXY_URL=https://proxy.example.com \
#     -DPROXY_USERNAME=user \
#     -DPROXY_PASSWORD=secret \
#     -DPROXY_ROUTES=routes.txt \
#     -DTLS_VERIFY=ON \
#     -P autotools.cmake
#
# Optional: add -DVALIDATE_ONLY=ON to validate arguments without creating directories,
# downloading archives, extracting sources, running build commands, or installing files.
#
# Created structure:
#   WORK_DIR/
#     downloads/  Source archives named m4.tar.gz, libtool.tar.gz, autoconf.tar.gz, and automake.tar.gz.
#     sources/    Per-package directories containing extracted source trees.
#     install/    Installed Autotools programs and support files.
# Existing files under WORK_DIR may be replaced.
#
# PROXY_ROUTES format:
#   Each non-empty line is: <HTTPS origin> <proxy path>
#   Separate the fields with exactly one space. Comments are not supported.
#   The origin has no trailing slash. The proxy path is relative, without leading or trailing slashes.
#   Origins and proxy paths must each be unique.
# Example:
#   https://ftp.gnu.org repo/extras

# --------------------------------------------------------- Functions ---------------------------------------------------------
function(require_args)
    cmake_parse_arguments(PARSE_ARGV 0 _require "" "DESCRIPTION" "ARGS")

    if(NOT _require_ARGS)
        message(FATAL_ERROR "require_args() needs ARGS")
    endif()

    set(_help "Usage:\n  cmake")
    foreach(_arg IN LISTS _require_ARGS)
        string(TOLOWER "${_arg}" _arg_lower)
        string(APPEND _help " -D${_arg}=<${_arg_lower}>")
    endforeach()
    string(APPEND _help " -P \"${CMAKE_SCRIPT_MODE_FILE}\"")
    if(_require_DESCRIPTION)
        string(APPEND _help "\n\n${_require_DESCRIPTION}")
    endif()

    foreach(_arg IN LISTS _require_ARGS)
        message(CHECK_START "Checking required argument ${_arg}")
        if(NOT DEFINED ${_arg} OR "${${_arg}}" STREQUAL "")
            message(CHECK_FAIL "missing")
            message(NOTICE "${_help}")
            message(FATAL_ERROR "Missing required argument: ${_arg}")
        endif()

        string(TOLOWER "${_arg}" _arg_lower)
        set("_${_arg_lower}" "${${_arg}}" PARENT_SCOPE)
        message(CHECK_PASS "provided")
    endforeach()
endfunction()

function(download_archive)
    set(_one_value_args
        NAME
        URL
        DESTINATION_FILE
        PROXY_URL
        PROXY_USERNAME
        PROXY_PASSWORD
        TLS_VERIFY
    )
    cmake_parse_arguments(PARSE_ARGV 0 _download "" "${_one_value_args}" "ROUTES")

    foreach(_arg IN LISTS _one_value_args)
        if(NOT DEFINED _download_${_arg} OR "${_download_${_arg}}" STREQUAL "")
            message(FATAL_ERROR "download_archive() requires ${_arg}")
        endif()
    endforeach()
    if(NOT _download_ROUTES)
        message(FATAL_ERROR "download_archive() requires ROUTES")
    endif()

    set(_proxy_download_url "")
    foreach(_route IN LISTS _download_ROUTES)
        string(REPLACE " " ";" _fields "${_route}")
        list(LENGTH _fields _field_count)
        if(NOT _field_count EQUAL 2)
            message(FATAL_ERROR "Invalid proxy route: ${_route}")
        endif()

        list(GET _fields 0 _origin)
        list(GET _fields 1 _proxy_path)
        string(FIND "${_download_URL}" "${_origin}" _origin_position)
        if(_origin_position EQUAL 0)
            string(LENGTH "${_origin}" _origin_length)
            string(SUBSTRING "${_download_URL}" ${_origin_length} -1 _url_suffix)
            set(_proxy_download_url "${_download_PROXY_URL}/${_proxy_path}${_url_suffix}")
            break()
        endif()
    endforeach()

    if(_proxy_download_url STREQUAL "")
        message(FATAL_ERROR "URL is not routed through the configured proxy: ${_download_URL}")
    endif()

    message(CHECK_START "Downloading ${_download_NAME}")
    file(DOWNLOAD
        "${_proxy_download_url}"
        "${_download_DESTINATION_FILE}"
        SHOW_PROGRESS
        TLS_VERIFY "${_download_TLS_VERIFY}"
        TIMEOUT 120
        STATUS _status
        USERPWD "${_download_PROXY_USERNAME}:${_download_PROXY_PASSWORD}"
    )

    list(GET _status 0 _status_code)
    list(GET _status 1 _status_message)
    if(NOT _status_code EQUAL 0)
        message(CHECK_FAIL "${_status_code}: ${_status_message}")
        file(REMOVE "${_download_DESTINATION_FILE}")
        message(FATAL_ERROR "Download failed for ${_download_NAME}")
    endif()
    message(CHECK_PASS "saved ${_download_DESTINATION_FILE}")
endfunction()

function(invoke)
    cmake_parse_arguments(
        PARSE_ARGV 0
        _invoke
        ""
        "WORKING_DIRECTORY"
        "COMMAND;ENV"
    )

    foreach(_arg IN ITEMS WORKING_DIRECTORY COMMAND ENV)
        if(NOT DEFINED _invoke_${_arg} OR "${_invoke_${_arg}}" STREQUAL "")
            message(FATAL_ERROR "invoke() requires ${_arg}")
        endif()
    endforeach()

    string(JOIN " " _command_display ${_invoke_COMMAND})

    message(CHECK_START "Running ${_command_display}")
    execute_process(
        COMMAND "${CMAKE_COMMAND}" -E env ${_invoke_ENV} -- ${_invoke_COMMAND}
        WORKING_DIRECTORY "${_invoke_WORKING_DIRECTORY}"
        RESULT_VARIABLE _result
    )

    if(NOT _result EQUAL 0)
        message(CHECK_FAIL "exit code ${_result}")
        message(FATAL_ERROR
            "Command failed: ${_command_display}\n"
            "Working directory: ${_invoke_WORKING_DIRECTORY}"
        )
    endif()
    message(CHECK_PASS "completed")
endfunction()

function(build)
    set(_one_value_args SOURCE_DIR INSTALL_PREFIX MAKE_PROGRAM JOBS PATH)
    cmake_parse_arguments(PARSE_ARGV 0 _build "" "${_one_value_args}" "")

    foreach(_arg IN LISTS _one_value_args)
        if(NOT DEFINED _build_${_arg} OR "${_build_${_arg}}" STREQUAL "")
            message(FATAL_ERROR "build() requires ${_arg}")
        endif()
    endforeach()

    invoke(
        WORKING_DIRECTORY "${_build_SOURCE_DIR}"
        ENV "PATH=${_build_PATH}"
        COMMAND ./configure "--prefix=${_build_INSTALL_PREFIX}"
    )
    invoke(
        WORKING_DIRECTORY "${_build_SOURCE_DIR}"
        ENV "PATH=${_build_PATH}"
        COMMAND "${_build_MAKE_PROGRAM}" "-j${_build_JOBS}"
    )
    invoke(
        WORKING_DIRECTORY "${_build_SOURCE_DIR}"
        ENV "PATH=${_build_PATH}"
        COMMAND "${_build_MAKE_PROGRAM}" install
    )
endfunction()
# ----------------------------------------------------- End of functions -----------------------------------------------------

cmake_minimum_required(VERSION 3.20)

require_args(
    ARGS
        WORK_DIR
        PROXY_URL
        PROXY_USERNAME
        PROXY_PASSWORD
        PROXY_ROUTES
        TLS_VERIFY
    DESCRIPTION [=[
Required arguments:
  -DWORK_DIR=<path>                 Root directory for all generated files.
  -DPROXY_URL=<https-url>           Base URL of the asset proxy.
  -DPROXY_USERNAME=<value>          Proxy username; never printed by this script.
  -DPROXY_PASSWORD=<value>          Proxy password; never printed by this script.
  -DPROXY_ROUTES=<path>             Existing repository routes.txt file.
  -DTLS_VERIFY=<ON|OFF>             Whether HTTPS certificates are verified.

Optional argument:
  -DVALIDATE_ONLY=ON  Validate all inputs, then exit without side effects.

Created structure:
  WORK_DIR/
    downloads/  Source archives named m4.tar.gz, libtool.tar.gz, autoconf.tar.gz, and automake.tar.gz.
    sources/    Per-package directories containing extracted source trees.
    install/    Installed Autotools programs and support files.

PROXY_ROUTES format:
  Each non-empty line is: <HTTPS origin> <proxy path>
  Separate the fields with exactly one space. Comments are not supported.
  The origin has no trailing slash. The proxy path is relative, without leading or trailing slashes.
  Origins and proxy paths must each be unique.
Example:
  https://ftp.gnu.org repo/extras

Effect: creates missing directories in the WORK_DIR structure above; downloads four GNU
archives through the configured proxy; extracts and builds them in dependency order; and writes
download and build output to the console. Existing archives, extracted files, and installed
files under WORK_DIR may be replaced. CMake finds gmake or make and uses every detected logical
CPU. The process environment is inherited, with WORK_DIR/install/bin prepended to its current
PATH. No paths outside WORK_DIR are created or modified.
Relative paths are resolved against the directory from which cmake is invoked.
]=]
)

set(_validate_only OFF)
if(DEFINED VALIDATE_ONLY)
    set(_validate_only "${VALIDATE_ONLY}")
endif()

string(TOUPPER "${_validate_only}" _validate_only)
if(NOT _validate_only MATCHES "^(ON|OFF|TRUE|FALSE|1|0)$")
    message(FATAL_ERROR "VALIDATE_ONLY must be ON or OFF")
endif()

string(TOUPPER "${_tls_verify}" _tls_verify)
if(NOT _tls_verify MATCHES "^(ON|OFF|TRUE|FALSE|1|0)$")
    message(FATAL_ERROR "TLS_VERIFY must be ON or OFF")
endif()

foreach(_path_name IN ITEMS work_dir proxy_routes)
    cmake_path(
        ABSOLUTE_PATH _${_path_name}
        BASE_DIRECTORY "${CMAKE_CURRENT_BINARY_DIR}"
        NORMALIZE
    )
endforeach()

set(_download_dir "${_work_dir}/downloads")
set(_source_dir "${_work_dir}/sources")
set(_install_prefix "${_work_dir}/install")

if(NOT EXISTS "${_proxy_routes}")
    message(FATAL_ERROR "PROXY_ROUTES does not exist: ${_proxy_routes}")
endif()

message(CHECK_START "Finding make")
find_program(_make_program NAMES gmake make)
if(NOT _make_program)
    message(CHECK_FAIL "not found")
    message(FATAL_ERROR "GNU make is required but neither gmake nor make was found in PATH")
endif()
message(CHECK_PASS "${_make_program}")

cmake_host_system_information(RESULT _jobs QUERY NUMBER_OF_LOGICAL_CORES)
if(NOT _jobs MATCHES "^[1-9][0-9]*$")
    set(_jobs 1)
endif()
message(STATUS "Using ${_jobs} parallel make jobs")

message(CHECK_START "Loading proxy routes")
file(STRINGS "${_proxy_routes}" _routes)
if(NOT _routes)
    message(CHECK_FAIL "empty")
    message(FATAL_ERROR "PROXY_ROUTES is empty: ${_proxy_routes}")
endif()
message(CHECK_PASS "loaded")

if(_validate_only)
    message(STATUS "Arguments are valid; VALIDATE_ONLY requested no side effects")
    return()
endif()

message(CHECK_START "Creating WORK_DIR structure")
file(MAKE_DIRECTORY "${_download_dir}" "${_source_dir}" "${_install_prefix}")
message(CHECK_PASS "created")

set(_build_path "${_install_prefix}/bin:$ENV{PATH}")

# ORDER MATTERS!!! m4 must precede libtool and autoconf; autoconf must precede automake.
set(_urls
    https://ftp.gnu.org/gnu/m4/m4-1.4.21.tar.gz
    https://ftp.gnu.org/gnu/libtool/libtool-2.6.2.tar.gz
    https://ftp.gnu.org/gnu/autoconf/autoconf-2.73.tar.gz
    https://ftp.gnu.org/gnu/automake/automake-1.18.tar.gz
)

foreach(_url IN LISTS _urls)
    cmake_path(GET _url FILENAME _source_archive)
    string(REGEX REPLACE "\\.tar\\.gz$" "" _extracted_directory "${_source_archive}")
    string(REGEX REPLACE "-[0-9].*$" "" _name "${_extracted_directory}")
    set(_archive "${_download_dir}/${_name}.tar.gz")

    download_archive(
        NAME "${_name}"
        URL "${_url}"
        DESTINATION_FILE "${_archive}"
        PROXY_URL "${_proxy_url}"
        PROXY_USERNAME "${_proxy_username}"
        PROXY_PASSWORD "${_proxy_password}"
        TLS_VERIFY "${_tls_verify}"
        ROUTES ${_routes}
    )

    set(_package_source_root "${_source_dir}/${_name}")
    message(CHECK_START "Extracting ${_name}")
    file(MAKE_DIRECTORY "${_package_source_root}")
    file(ARCHIVE_EXTRACT INPUT "${_archive}" DESTINATION "${_package_source_root}")
    set(_package_source_dir "${_package_source_root}/${_extracted_directory}")
    if(NOT EXISTS "${_package_source_dir}/configure")
        message(CHECK_FAIL "missing ${_package_source_dir}/configure")
        message(FATAL_ERROR "Archive for ${_name} did not contain ${_extracted_directory}")
    endif()
    message(CHECK_PASS "extracted ${_package_source_dir}")

    build(
        SOURCE_DIR "${_package_source_dir}"
        INSTALL_PREFIX "${_install_prefix}"
        MAKE_PROGRAM "${_make_program}"
        JOBS "${_jobs}"
        PATH "${_build_path}"
    )
endforeach()
