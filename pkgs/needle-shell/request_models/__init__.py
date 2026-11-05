from needle_shell.request_models.base import BaseRequest
from needle_shell.request_models.fd_request import FdRequest
from needle_shell.request_models.rg_request import RgRequest
from needle_shell.request_models.view_request import ViewRequest
from needle_shell.request_models.ls_request import LsRequest
from needle_shell.request_models.recent_request import RecentRequest
from needle_shell.request_models.du_request import DuRequest
from needle_shell.request_models.sys_request import SysRequest
from needle_shell.request_models.vram_request import VramRequest

ALL_REQUESTS = [FdRequest, RgRequest, ViewRequest, LsRequest, RecentRequest, DuRequest, SysRequest, VramRequest]
