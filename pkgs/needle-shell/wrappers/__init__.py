from needle_shell.wrappers.fd_wrapper import FdWrapper
from needle_shell.wrappers.rg_wrapper import RgWrapper
from needle_shell.wrappers.view_wrapper import ViewWrapper
from needle_shell.wrappers.ls_wrapper import LsWrapper
from needle_shell.wrappers.recent_wrapper import RecentWrapper
from needle_shell.wrappers.du_wrapper import DuWrapper
from needle_shell.wrappers.sys_wrapper import SysWrapper
from needle_shell.wrappers.vram_wrapper import VramWrapper

# Maps request class name → wrapper instance
WRAPPER_MAP = {
    "FdRequest": FdWrapper(),
    "RgRequest": RgWrapper(),
    "ViewRequest": ViewWrapper(),
    "LsRequest": LsWrapper(),
    "RecentRequest": RecentWrapper(),
    "DuRequest": DuWrapper(),
    "SysRequest": SysWrapper(),
    "VramRequest": VramWrapper(),
}
