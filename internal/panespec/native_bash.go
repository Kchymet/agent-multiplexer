package panespec

// Interactive Bash ignores BASH_ENV and login Bash ignores --rcfile.
// Keep native profile selection, login_shell and logout behavior. For -c,
// insert a fixed source line after startup, before the original command.
// Never eval or interpolate the user's command into shell syntax. Bash keeps
// parsing options after -c (e.g. -ic -l), including options with operands.
// Run the launcher with -p so it doesn't itself source the user's BASH_ENV.
// Namespaced scratch variables avoid changing exported user variables.
const bashLauncher = `_amux_args=("$@")
_amux_command=no _amux_login=no _amux_interactive=no
while (( $# )); do
    case $1 in
        -|--) shift; break ;;
        --login) _amux_login=yes ;;
        --rcfile|--init-file)
            (( $# >= 2 )) || break
            shift ;;
        --*) ;;
        [-+]?*)
            _amux_opt=$1
            [[ $_amux_opt == *c* ]] && _amux_command=yes
            [[ $_amux_opt == *i* ]] && _amux_interactive=yes
            [[ $_amux_opt == *l* ]] && _amux_login=yes
            # Each o/O consumes an operand, even in a cluster like -lico.
            while [[ $_amux_opt == *[oO]* ]] && (( $# >= 2 )); do
                shift
                _amux_opt=${_amux_opt#*[oO]}
            done ;;
        *) break ;;
    esac
    shift
done
if [[ $_amux_command == yes ]]; then
    if (( $# )) && [[ $_amux_interactive == yes || $_amux_login == yes ]]; then
        _amux_args[${#_amux_args[@]}-$#]="$_amux_restore"$'\n'"$1"
    fi
elif [[ $_amux_interactive == yes || ( $# == 0 && -t 0 && -t 2 ) ]]; then
    if [[ $_amux_login == yes ]]; then
        # Restore the original prompt hook before running it the first time.
        _amux_before="unset PROMPT_COMMAND"
        if [[ ${PROMPT_COMMAND+x} ]]; then
            printf -v _amux_before 'PROMPT_COMMAND=%q' "$PROMPT_COMMAND"
        fi
        export PROMPT_COMMAND="$_amux_before; $_amux_restore"$'\n'"${PROMPT_COMMAND-}"
    else
        exec "$_amux_bash" --rcfile "$_amux_tools/bash_rc" "${_amux_args[@]}"
    fi
fi
exec "$_amux_bash" "${_amux_args[@]}"
`
