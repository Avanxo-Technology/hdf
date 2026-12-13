# HDF with Claude Code: guides

Step-by-step guides for people who set up and run HDF projects with Claude
Code. The reference for each command is in `../cli/README.md`.

| You want to | Guide |
| --- | --- |
| Understand the parts and how they work together | [How it works](how-it-works.md) |
| Prepare a computer that has never run HDF | [New machine](new-machine.md) |
| Start HDF in a project that does not have it | [New project](new-project.md) |
| Say what the agent needs: tools, services, test data | [Agent files](agent-files.md) |
| Let the agent reach a host, or see which ones it reaches | [The agent's firewall](firewall.md) |
| Work on a project that already has HDF, on another computer | [Existing project on a new machine](existing-project.md) |
| Get the agent's keys (GitHub, tracker, Claude) | [Keys](keys.md) |
| Rename a project, remove it, or remove HDF from a machine | [Rename and remove](rename-and-remove.md) |
| Make or install your organization's pack (profile, plugin, tracker adapter) | [Organization packs](org-packs.md) |
| Fix a problem | [Troubleshooting](troubleshooting.md) |

## Words in these guides

- **Specialist**: the person who owns the project's tasks. The specialist
  plans, approves and accepts. Claude sessions on the specialist's machine
  only read code and infrastructure (HDF rule 19).
- **Agent**: Claude Code in a container. It does the work (generator) or
  checks it (evaluator), each in its own container and context.
- **Tracker**: where the tasks are (Plane, or the tracker your organization
  uses). `hdf` reaches it through an adapter (`hdf-tracker-<name>`).
- **Organization pack**: a git repository of your organization with its
  profile, its Claude Code plugin and its tracker adapter. `hdf org add`
  installs it.
- **Profile**: the rules of the organization (`hdf/org-profile.yml`, copied
  from the organization's pack) and of the project (`hdf/profile.yml`). A
  project can only be stricter than the organization.
