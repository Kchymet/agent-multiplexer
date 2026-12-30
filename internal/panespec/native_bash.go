package panespec

// Interactive Bash ignores BASH_ENV and login Bash ignores --rcfile.
// Keep native profile selection, login_shell and logout behavior. For -c,
// insert a fixed source line after startup, before the original command.
// Never eval or interpolate the user's command into shell syntax. Bash keeps
// parsing options after -c (e.g. -ic -l), including options with operands.
// Run the launcher with -p so it doesn't itself source the user's BASH_ENV.
const bashLauncher = `args=("$@")
command=no login=no interactive=no
while (( $# )); do
    case $1 in
        --) shift; break ;;
        --login) login=yes ;;
        --rcfile|--init-file|-o|-O|+o|+O)
            (( $# >= 2 )) || break
            shift ;;
        --*|+*) ;;
        -?*)
            [[ $1 == *c* ]] && command=yes
            [[ $1 == *i* ]] && interactive=yes
            [[ $1 == *l* ]] && login=yes ;;
        *) break ;;
    esac
    shift
done
if [[ $command == yes ]]; then
    if (( $# )) && [[ $interactive == yes || $login == yes ]]; then
        args[${#args[@]}-$#]="$restore"$'\n'"$1"
    fi
elif [[ $interactive == yes || ( $# == 0 && -t 0 && -t 2 ) ]]; then
    if [[ $login == yes ]]; then
        # Login shells without -c have no rc hook. Restore at first prompt.
        export PROMPT_COMMAND="unset PROMPT_COMMAND; $restore${PROMPT_COMMAND:+; $PROMPT_COMMAND}"
    else
        exec "$bash" --rcfile "$tools/bash_rc" "${args[@]}"
    fi
fi
exec "$bash" "${args[@]}"
`
