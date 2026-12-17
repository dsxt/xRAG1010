# Django

> 口径：2026-12-17。性质：阅读笔记。由 `01-面试手册-后端到Infra.md` 第 9 节移入，章节号保留。
> 生产步骤仍以架构模块为准。旧节号对照见 `01-面试手册-后端到Infra.md`。


## 9. Django（ORM、DRF、graphene-django、AWS 部署、平台升级）★★★

> 适用岗位：Python / Django 后端、平台重构、Python 升级、AWS（ECS / Lambda）方向。FastAPI（第 8 节）多用于新项目和 AI 服务，Django 多用于存量业务平台。这类岗位的面试重点是：ORM 性能、GraphQL 原理、升级路线和向后兼容，以及在 AWS 上怎么部署和排障。

### 9.1 2026 年的版本格局（升级题的前提）

| 版本 | 发布 | 支持的 Python | 安全支持截止 | 要点 |
|---|---|---|---|---|
| 4.2 LTS | 2023-04 | 3.8–3.12 | 2026-04（已结束） | 最后一个支持 Python 3.8 / 3.9 的版本；开始支持 psycopg 3 |
| 5.2 LTS | 2025-04 | 3.10–3.14 | 2028-04 | 最后一个支持 3.10 / 3.11 的版本；复合主键、`shell` 自动导入模型 |
| 6.0 | 2025-12 | 3.12–3.14 | 2027-04 | 内置后台任务框架（只负责定义和入队，执行要靠外部 worker）、原生 CSP、模板片段；`DEFAULT_AUTO_FIELD` 默认改为 `BigAutoField` |
| 6.1 | 2026-08 | 3.12–3.15 | 2027-12 | 字段获取模式 `fetch_mode()`、数据库级 `on_delete`（`DB_CASCADE` 等）、`MAILERS` 多邮件后端 |

5.2 的延长支持到 2028-04、6.1 发布说明日期 2026-08-05、以及 6.1.3 起的 Python 3.15，见 `04-Agent架构/11-外部事实出处.md` §21。表里 6.0、6.1 的支持截止月没有在那一节打开，待核。

- 按 DEP 20，原计划的 7.0 / 7.1 改用日历版本号，叫 Django 2028 / 2029，弃用警告类也随之改名（`RemovedInDjango2028Warning`）。
- Python 3.8、3.9、3.10 已分别在 2024-10、2025-10、2026-10 停止安全更新。JD 写"精通 Python 3.8+"，说明平台大概率还跑在 3.8 / 3.9 上，升级是刚需。
- **第三方生态以打开过的发布页为准**，见 `04-Agent架构/11-外部事实出处.md` §21：
  - DRF 3.18.0（2026-08-07）去掉 Django 4.2、5.0、5.1，并加入 6.1。发布说明没有逐条写仍支持 5.2 和 6.0。
  - PyPI 上 graphene-django 3.2.3 的依赖是 `Django>=3.2`，没有 `Django<6`。标签日期是 2025-03-13。主分支 `setup.py` 里的 `<6` 不是这一版的发布元数据。
  - strawberry-django 的版本和 Django 范围待核。
  - 打开的 Lambda 页是中国区文档：`python3.12`–`python3.14` 在支持表里，`python3.15` 是公开预览，目标月写 2026-11。全球商用区页面和 `python3.11` 的弃用月没有打开。
- 结论：2026 年下半年，一个"Python 3.8 + Django 3.2 / 4.2"的平台，合理的升级目标通常是 **Python 3.12 / 3.13 + Django 5.2 LTS**。

### 9.2 请求生命周期与中间件

```text
客户端 → ALB / Nginx → Gunicorn（WSGI）或 Uvicorn（ASGI）worker
  → 中间件 __call__ 按 MIDDLEWARE 顺序进入（洋葱模型，响应时逆序返回）
  → URLConf 解析（path / re_path → 视图 + 参数）→ 各中间件的 process_view
  → 视图（FBV / CBV / DRF APIView / GraphQLView）→ ORM → 数据库
  → 响应逐层返回；视图抛出未处理异常时，逆序调用各中间件的 process_exception
```

- **顺序有依赖**：`SecurityMiddleware` 放最前；`SessionMiddleware` 必须在 `AuthenticationMiddleware` 之前（认证要读会话）；`CsrfViewMiddleware` 要在依赖 CSRF 校验结果的中间件之前。
- **ASGI 下的同步中间件有额外开销**：链路里只要有一个只支持同步的中间件，Django 就要在这一层做同步/异步切换（线程池），每个请求都多付一次代价。全异步部署时，中间件要声明 `async_capable = True` 并分别处理协程和普通函数两种 `get_response`，或者用 `@sync_and_async_middleware` 写函数式中间件。
- `AppConfig.ready()` 里注册信号、做启动检查；不要在模块导入阶段访问数据库（迁移、`collectstatic` 时会出错）。

```python
import logging
import time
import uuid

from django.http import JsonResponse

logger = logging.getLogger("access")


class RequestContextMiddleware:
    def __init__(self, get_response):
        self.get_response = get_response

    def __call__(self, request):
        request.request_id = request.headers.get("X-Request-ID") or uuid.uuid4().hex
        start = time.perf_counter()
        response = self.get_response(request)
        response["X-Request-ID"] = request.request_id
        logger.info(
            "%s %s %s %.1fms", request.method, request.path, response.status_code,
            (time.perf_counter() - start) * 1000, extra={"request_id": request.request_id},
        )
        return response

    def process_exception(self, request, exception):
        logger.exception("unhandled error", extra={"request_id": request.request_id})
        return JsonResponse({"error": "internal_error", "request_id": request.request_id}, status=500)
```

### 9.3 ORM：查询原理与性能优化 ★★★

- **QuerySet 是惰性的**：链式调用只是拼 SQL，迭代、`list()`、`len()`、`bool()`、带步长的切片时才执行；结果缓存在这个 QuerySet 上，重复迭代不再查库，但 `qs.filter(...)` 会生成新的 QuerySet，重新查询。判断有没有数据用 `.exists()`，计数用 `.count()`，不要 `len(qs)` 把整张表拉进内存。
- **两种预加载**：

| | `select_related` | `prefetch_related` |
|---|---|---|
| 适用关系 | 正向 ForeignKey、OneToOne | 反向外键、ManyToMany、GenericForeignKey |
| 实现 | 一条 SQL 做 JOIN | 每个关系额外一条 `WHERE id IN (...)`，在 Python 里拼装 |
| 注意 | JOIN 太多会让结果集行数和宽度膨胀 | 用 `Prefetch("items", queryset=...)` 给子查询再加 `select_related`、过滤、排序；`to_attr` 把结果存成列表属性 |

- **只取需要的列**：`only()` / `defer()`（之后访问被延迟的字段会再查一次）；`values()` / `values_list()` 直接返回字典或元组，省掉模型实例化，适合导出和统计。
- **把计算交给数据库**：`F()`（避免"读出来改了再写回去"的并发覆盖）、`Q()` 组合条件、`annotate()` / `aggregate()`、`Subquery` + `OuterRef`、`Exists`。
- **批量操作**：`bulk_create(batch_size=...)`、`bulk_update(objs, fields)`、`QuerySet.update()`、`QuerySet.delete()`。注意 `bulk_create`、`bulk_update`、`update()` **不调用 `save()`，也不发 `pre_save` / `post_save` 信号**（`QuerySet.delete()` 仍会发删除信号）。大结果集用 `.iterator(chunk_size=2000)` 流式读取，不缓存全部结果。
- **事务**：`transaction.atomic()` 可以嵌套，内层是 savepoint；`ATOMIC_REQUESTS=True` 让每个请求一个事务，写起来简单，但容易变成长事务。**发消息、调外部接口要放进 `transaction.on_commit()`**：否则事务回滚了消息却已经发出去，或者消费者先收到消息、却读不到还没提交的数据。
- **并发扣减**：库存、额度这类计数优先用条件更新 `filter(pk=..., stock__gte=n).update(stock=F("stock") - n)`，一条 SQL 同时完成"检查 + 扣减"，返回受影响行数，为 0 就是不够。需要先读后判断的复杂逻辑再用 `select_for_update()`；PostgreSQL 上做任务抢占可以加 `skip_locked=True`。
- **索引**：`Meta.indexes`（联合索引、带 `condition=` 的部分索引、PostgreSQL 的 `GinIndex` / `BrinIndex`）、`UniqueConstraint`；用 `qs.explain()` 看执行计划（见 2.4）。
- **连接管理**：默认每个请求结束就关闭连接。`CONN_MAX_AGE=60` 复用持久连接，配合 `CONN_HEALTH_CHECKS=True`；Django 5.1+ 在 PostgreSQL + psycopg 3 下支持内置连接池（`"OPTIONS": {"pool": True}`）。总连接数 = 任务数 × 每任务 worker 数 × 每 worker 连接数，ECS 一扩容就容易打满 RDS，常用 RDS Proxy 或 PgBouncer 兜底；PgBouncer 事务池模式下不要再开 Django 连接池，并设置 `DISABLE_SERVER_SIDE_CURSORS = True`。
- **发现 N+1**：测试里用 `assertNumQueries`（pytest-django 用 `django_assert_num_queries`）锁死查询次数；开发环境用 django-debug-toolbar。Django 6.1 新增字段获取模式：`fetch_mode(models.FETCH_RAISE)` 让隐式查询直接抛 `FieldFetchBlocked`；`FETCH_PEERS` 把"逐条补查"自动合并为一次批量查询，相当于按需的 `prefetch_related`。

```python
# shop/models.py
from django.conf import settings
from django.db import models


class Customer(models.Model):
    user = models.OneToOneField(settings.AUTH_USER_MODEL, null=True, on_delete=models.SET_NULL, related_name="customer")
    name = models.CharField(max_length=64)
    tier = models.CharField(max_length=16, default="normal")


class Product(models.Model):
    sku = models.CharField(max_length=32, unique=True)
    title = models.CharField(max_length=128)
    price_cents = models.PositiveIntegerField()
    stock = models.PositiveIntegerField(default=0)


class Order(models.Model):
    class Status(models.TextChoices):
        PENDING = "pending"
        PAID = "paid"
        CANCELLED = "cancelled"

    customer = models.ForeignKey(Customer, on_delete=models.PROTECT, related_name="orders")
    status = models.CharField(max_length=16, choices=Status.choices, default=Status.PENDING)
    created_at = models.DateTimeField(auto_now_add=True)

    class Meta:
        indexes = [
            models.Index(fields=["customer", "-created_at"]),
            # 只索引待支付订单，超时关单任务扫描时用
            models.Index(fields=["created_at"], name="order_pending_idx", condition=models.Q(status="pending")),
        ]


class OrderItem(models.Model):
    order = models.ForeignKey(Order, on_delete=models.CASCADE, related_name="items")
    product = models.ForeignKey(Product, on_delete=models.PROTECT)
    quantity = models.PositiveIntegerField()
    unit_price_cents = models.PositiveIntegerField()
```

```python
# shop/services.py
import logging
from collections.abc import Callable

from django.db import transaction
from django.db.models import F, Prefetch, Sum

from .models import Order, OrderItem, Product

logger = logging.getLogger(__name__)


class InsufficientStock(Exception):
    pass


def order_queryset(user):
    """列表、详情、GraphQL 共用：一次 JOIN 取客户和总价，一次 IN 查询取明细和商品"""
    return (
        Order.objects.filter(customer__user=user)
        .select_related("customer")
        .prefetch_related(Prefetch("items", queryset=OrderItem.objects.select_related("product")))
        .annotate(total_cents=Sum(F("items__quantity") * F("items__unit_price_cents")))
        .order_by("-created_at", "-id")
    )


def list_orders_naive(user) -> list[dict]:
    result = []
    for order in Order.objects.filter(customer__user=user):
        result.append({
            "id": order.id,
            "customer": order.customer.name,
            "items": [(i.product.sku, i.quantity) for i in order.items.all()],
        })
    return result


def list_orders(user) -> list[dict]:
    return [
        {
            "id": order.id,
            "customer": order.customer.name,
            "items": [(i.product.sku, i.quantity) for i in order.items.all()],
            "total_cents": order.total_cents,
        }
        for order in order_queryset(user)
    ]


def notify_order_created(order_id: int) -> None:
    """生产环境发到 SQS / EventBridge，由 Lambda 异步处理（见 9.7）"""
    logger.info("order created: %s", order_id)


def place_order(customer_id: int, lines: dict[str, int], on_created: Callable[[int], None]) -> Order:
    with transaction.atomic():
        products = {p.sku: p for p in Product.objects.filter(sku__in=lines)}
        missing = set(lines) - products.keys()
        if missing:
            raise InsufficientStock(f"unknown sku: {sorted(missing)}")
        for sku, qty in lines.items():
            updated = Product.objects.filter(pk=products[sku].pk, stock__gte=qty).update(stock=F("stock") - qty)
            if not updated:
                raise InsufficientStock(f"{sku} 库存不足")
        order = Order.objects.create(customer_id=customer_id)
        OrderItem.objects.bulk_create([
            OrderItem(order=order, product=products[sku], quantity=qty, unit_price_cents=products[sku].price_cents)
            for sku, qty in lines.items()
        ])
        transaction.on_commit(lambda: on_created(order.id))
    return order
```

实测（SQLite，10 个订单、每单 3 条明细）：`list_orders_naive` 执行 **51 条** SQL（订单 1 条 + 每单查客户 10 条 + 每单查明细 10 条 + 每条明细查商品 30 条），`list_orders` 只有 **2 条**。`place_order` 中任何一个 SKU 库存不足都会抛异常，整个事务回滚，前面已经扣减的库存也会恢复，`on_created` 不会被调用。

### 9.4 DRF：序列化、视图集、权限、分页与版本

- **Serializer** 负责校验和输入输出转换；`ModelSerializer` 根据模型自动生成字段。嵌套序列化器只负责"怎么展示"，**查询优化必须在视图的 `get_queryset` 里做**，否则每个嵌套字段都会触发 N+1。
- **ViewSet + Router**：`ModelViewSet` 自带增删改查；只读接口用 `ReadOnlyModelViewSet`；自定义动作用 `@action`。
- **权限**：`permission_classes` 控制能不能调接口；对象级权限 `has_object_permission` 只在 `get_object()` 时检查，**列表接口要靠 `get_queryset` 过滤**，不能依赖它。
- **限流**：`ScopedRateThrottle` + `throttle_scope`，计数存在缓存里，多进程、多任务部署要用 Redis 缓存。
- **分页**：大表用 `CursorPagination`（基于排序字段做游标，不用 `OFFSET`，深翻页不变慢，数据插入时也不重复不丢）；`PageNumberPagination` 要做 `COUNT(*)`，大表很慢。
- **版本**：`AcceptHeaderVersioning` / `URLPathVersioning`，视图和序列化器里通过 `request.version` 做兼容分支，是"重构但向后兼容"的常用手段（见 9.8）。

```python
# shop/api.py
from rest_framework import permissions, serializers, status, viewsets
from rest_framework.exceptions import ValidationError
from rest_framework.pagination import CursorPagination
from rest_framework.response import Response
from rest_framework.throttling import ScopedRateThrottle
from rest_framework.versioning import AcceptHeaderVersioning

from .models import Order, OrderItem
from .services import InsufficientStock, notify_order_created, order_queryset, place_order


class OrderItemSerializer(serializers.ModelSerializer):
    sku = serializers.CharField(source="product.sku", read_only=True)

    class Meta:
        model = OrderItem
        fields = ["sku", "quantity", "unit_price_cents"]


class OrderSerializer(serializers.ModelSerializer):
    customer = serializers.CharField(source="customer.name", read_only=True)
    items = OrderItemSerializer(many=True, read_only=True)
    total_cents = serializers.IntegerField(read_only=True)

    class Meta:
        model = Order
        fields = ["id", "status", "customer", "items", "total_cents", "created_at"]

    def to_representation(self, instance):
        data = super().to_representation(instance)
        request = self.context.get("request")
        if request is not None and request.version == "1":
            # v1 客户端读的是以"元"为单位的字符串金额，等调用方全部迁到 v2 再删
            data["amount"] = f"{(data['total_cents'] or 0) / 100:.2f}"
        return data


class PlaceOrderSerializer(serializers.Serializer):
    lines = serializers.DictField(child=serializers.IntegerField(min_value=1), allow_empty=False)


class OrderCursorPagination(CursorPagination):
    page_size = 20
    ordering = ("-created_at", "-id")


class OrderViewSet(viewsets.ReadOnlyModelViewSet):
    serializer_class = OrderSerializer
    permission_classes = [permissions.IsAuthenticated]
    pagination_class = OrderCursorPagination
    versioning_class = AcceptHeaderVersioning
    throttle_classes = [ScopedRateThrottle]
    throttle_scope = "orders"

    def get_queryset(self):
        return order_queryset(self.request.user)

    def create(self, request):
        payload = PlaceOrderSerializer(data=request.data)
        payload.is_valid(raise_exception=True)
        try:
            order = place_order(request.user.customer.id, payload.validated_data["lines"], on_created=notify_order_created)
        except InsufficientStock as e:
            raise ValidationError({"lines": [str(e)]}) from e
        order = self.get_queryset().get(pk=order.pk)
        return Response(self.get_serializer(order).data, status=status.HTTP_201_CREATED)
```

配套配置：`REST_FRAMEWORK = {"DEFAULT_VERSION": "2", "ALLOWED_VERSIONS": ["1", "2"], "DEFAULT_THROTTLE_RATES": {"orders": "120/min"}}`；路由 `router.register("orders", OrderViewSet, basename="order")`。老客户端请求头带 `Accept: application/json; version=1`，会额外拿到 `amount` 字段。

### 9.5 GraphQL 与 graphene-django ★★★

| | REST | GraphQL |
|---|---|---|
| 端点 | 按资源分多个 URL | 通常只有一个 `/graphql` |
| 返回字段 | 服务端决定，容易多取或少取 | 客户端按需选择字段，一次请求可以取多种资源 |
| 类型 | 靠 OpenAPI 文档约定 | Schema 强类型，可以自省，前端能自动生成类型 |
| 版本演进 | URL 或请求头加版本号 | 一般不分版本：只做加法，旧字段用 `deprecation_reason` 标记弃用，监控确认没人用了再删 |
| 缓存 | 天然支持 HTTP 缓存（GET + URL） | 大多是 POST，HTTP 缓存难做，要用持久化查询或在应用层缓存 |
| 难点 | 接口数量多 | N+1、查询复杂度攻击、按字段做权限、监控粒度（所有请求都打到同一个端点） |

**graphene-django 怎么用反射把 Django 模型变成 GraphQL 类型（按 graphene 3.4 / graphene-django 3.2 源码）**：

1. `DjangoObjectType` 继承自 graphene 的 `SubclassWithMeta`（元类 `SubclassWithMeta_Meta`）。定义子类时，`__init_subclass__` 用 `getattr(cls, "Meta", None)` 取出内部的 `Meta` 类，把它的属性（`model`、`fields`、`exclude`、`interfaces` 等）收集成关键字参数，再调用 `__init_subclass_with_meta__(**options)`。
2. `DjangoObjectType.__init_subclass_with_meta__` 调用 `construct_fields()`：通过 Django 的模型元数据 API `model._meta` 拿到本地字段、多对多字段和反向关系，再按 `fields` / `exclude` 过滤。
3. 每个 Django 字段交给 `convert_django_field()` 转换。它是一个 `functools.singledispatch` 泛型函数，**按字段的类型分派**：`CharField`→`String`、`IntegerField`→`Int`、`ForeignKey` / `OneToOneField`→指向关联类型的 `Field`、反向外键和多对多→`DjangoListField`（或 Connection）。关联类型通过 `Registry`（模型 → GraphQL 类型的注册表）延迟查找，所以类型的定义顺序无所谓，循环引用也没问题。带 `choices` 的字段默认转成 Enum。
4. 构建 schema 时，graphene 对每个字段执行 `getattr(类型类, f"resolve_{字段名}", None)` 找自定义 resolver；找不到就用默认 resolver：字典按键取值，对象用 `getattr(root, 字段名)`。所以模型上的属性、`@property`、`annotate()` 出来的值都能直接作为字段返回。
5. 执行查询时，graphql-core 对每个对象的每个字段调用 `resolver(root, info, **args)`，`info.context` 就是 Django 的 `request`，权限和租户信息都从这里取。

两个直接的推论：
- **嵌套字段是逐个对象解析的**。查询 `myOrders { customer { name } items { product { title } } }` 时，如果根 resolver 没有预加载，就是典型的 N+1。
- **某个类型重写了 `get_queryset`（常用来做权限过滤）以后，指向它的外键字段会改为"每个对象单独调一次 `get_node` 查库"**，根查询里的 `select_related` 对这个字段就失效了；反向列表字段也会在预加载结果上再调一次 `get_queryset`，里面只要加了 `filter`，预加载缓存就作废。这是源码里的行为，排查慢查询时很容易漏掉。

下面用纯 Python 复现这套机制，面试时可以边写边讲：

```python
from functools import singledispatch


class Field:
    def __init__(self):
        self.name = None


class CharField(Field):
    pass


class IntegerField(Field):
    pass


class ForeignKey(Field):
    def __init__(self, to):
        super().__init__()
        self.to = to


class ModelBase(type):
    """模仿 Django 的模型元类：把类属性里的字段收集到 cls._meta.fields"""

    def __new__(mcs, name, bases, attrs):
        fields = []
        for key, value in list(attrs.items()):
            if isinstance(value, Field):
                value.name = key
                fields.append(attrs.pop(key))
        cls = super().__new__(mcs, name, bases, attrs)
        cls._meta = type("Options", (), {"fields": fields, "model_name": name.lower()})
        return cls


class Model(metaclass=ModelBase):
    def __init__(self, **kwargs):
        for key, value in kwargs.items():
            setattr(self, key, value)


registry: dict[type, type] = {}


@singledispatch
def convert(field):
    raise TypeError(f"不支持的字段类型：{type(field).__name__}")


@convert.register
def _(field: CharField):
    return "String"


@convert.register
def _(field: IntegerField):
    return "Int"


@convert.register
def _(field: ForeignKey):
    return lambda: registry[field.to].__name__


class ObjectType:
    def __init_subclass__(cls, **kwargs):
        super().__init_subclass__(**kwargs)
        meta = getattr(cls, "Meta", None)
        if meta is None:
            return
        wanted = getattr(meta, "fields", None)
        cls._fields = {f.name: convert(f) for f in meta.model._meta.fields if wanted is None or f.name in wanted}
        registry[meta.model] = cls

    @classmethod
    def schema(cls) -> dict[str, str]:
        return {name: t() if callable(t) else t for name, t in cls._fields.items()}

    @classmethod
    def resolve(cls, root, field_name, **args):
        custom = getattr(cls, f"resolve_{field_name}", None)
        if custom is not None:
            return custom(root, **args)
        return getattr(root, field_name)


class Author(Model):
    name = CharField()


class Book(Model):
    title = CharField()
    pages = IntegerField()
    author = ForeignKey(Author)


class BookType(ObjectType):
    class Meta:
        model = Book
        fields = ("title", "author")

    def resolve_title(root, upper=False):
        return root.title.upper() if upper else root.title


# AuthorType 定义在 BookType 之后：ForeignKey 转换出来的是 lambda，用到时才查注册表
class AuthorType(ObjectType):
    class Meta:
        model = Author


book = Book(title="Two Scoops of Django", pages=500, author=Author(name="Daniel"))
print(BookType.schema())                              # {'title': 'String', 'author': 'AuthorType'}
print(BookType.resolve(book, "title", upper=True))    # TWO SCOOPS OF DJANGO
print(AuthorType.resolve(book.author, "name"))        # Daniel
```

用到的反射手段：元类在类创建时收集字段，`__init_subclass__` 读内部 `Meta`，`getattr` 按命名约定找 `resolve_*`，`singledispatch` 按类型分派，注册表加 lambda 延迟解析循环引用。

**graphene-django 实战**（复用 9.3 的模型和 `order_queryset`）：

```python
# shop/schema.py
import graphene
from graphene_django import DjangoObjectType
from graphql import GraphQLError

from .models import Customer, Order, OrderItem, Product
from .services import InsufficientStock, notify_order_created, order_queryset, place_order


class ProductType(DjangoObjectType):
    class Meta:
        model = Product
        fields = ("id", "sku", "title", "price_cents")


class OrderItemType(DjangoObjectType):
    class Meta:
        model = OrderItem
        fields = ("product", "quantity", "unit_price_cents")


class CustomerType(DjangoObjectType):
    class Meta:
        model = Customer
        fields = ("id", "name", "tier")


class OrderType(DjangoObjectType):
    total_cents = graphene.Int()
    amount = graphene.String(deprecation_reason="改用 totalCents（单位：分）")

    class Meta:
        model = Order
        fields = ("id", "status", "customer", "items", "created_at")

    def resolve_amount(root, info):
        return f"{(root.total_cents or 0) / 100:.2f}"


def require_user(info):
    user = info.context.user
    if not user.is_authenticated:
        raise GraphQLError("请先登录", extensions={"code": "UNAUTHENTICATED"})
    return user


class Query(graphene.ObjectType):
    my_orders = graphene.List(graphene.NonNull(OrderType), first=graphene.Int(default_value=20))

    def resolve_my_orders(root, info, first):
        return order_queryset(require_user(info))[: min(first, 100)]


class OrderLineInput(graphene.InputObjectType):
    sku = graphene.String(required=True)
    quantity = graphene.Int(required=True)


class PlaceOrder(graphene.Mutation):
    class Arguments:
        lines = graphene.List(graphene.NonNull(OrderLineInput), required=True)

    order = graphene.Field(OrderType)

    def mutate(root, info, lines):
        user = require_user(info)
        try:
            order = place_order(user.customer.id, {line.sku: line.quantity for line in lines}, on_created=notify_order_created)
        except InsufficientStock as e:
            raise GraphQLError(str(e), extensions={"code": "INSUFFICIENT_STOCK"}) from e
        return PlaceOrder(order=order_queryset(user).get(pk=order.pk))


class Mutation(graphene.ObjectType):
    place_order = PlaceOrder.Field()


schema = graphene.Schema(query=Query, mutation=Mutation)
```

```python
# shop/urls.py
from django.conf import settings
from django.urls import path
from django.views.decorators.csrf import csrf_exempt
from graphene.validation import DisableIntrospection, depth_limit_validator
from graphene_django.views import GraphQLView
from rest_framework.routers import DefaultRouter

from .api import OrderViewSet
from .schema import schema


class SafeGraphQLView(GraphQLView):
    validation_rules = (depth_limit_validator(max_depth=8),) + (() if settings.DEBUG else (DisableIntrospection,))


router = DefaultRouter()
router.register("orders", OrderViewSet, basename="order")

urlpatterns = [
    # 只接受 Bearer Token 时可以免 CSRF；如果用 Cookie 会话认证，必须保留 CSRF 校验
    path("graphql/", csrf_exempt(SafeGraphQLView.as_view(schema=schema))),
    *router.urls,
]
```

实测（10 个订单、每单 3 条明细）：查询 `myOrders { totalCents customer { name } items { quantity product { sku } } }` 只执行 **2 条** SQL。如果给 `ProductType` 加一个做过滤的 `get_queryset`，同样的查询会变成 **32 条**（每条明细都单独查一次商品）。深度超过 8 层的查询在校验阶段就被拒绝，根本不会执行。

**GraphQL 生产要点**：
- **防滥用**：限制查询深度（`depth_limit_validator`）、限制列表长度（resolver 里截断，Relay Connection 用 `RELAY_CONNECTION_MAX_LIMIT`）；生产环境关闭自省（`DisableIntrospection`）；按查询复杂度或耗时限流；高安全场景只接受预先登记的持久化查询。
- **权限**：在 resolver 或 `get_queryset` 里按 `info.context.user` 过滤，不要只在前端隐藏字段。字段级权限写进 resolver。
- **错误**：业务错误用 `GraphQLError(..., extensions={"code": ...})`，或者在 Mutation 的返回值里放 `errors` 字段。注意 GraphQL 出错时 HTTP 状态码往往仍是 200，监控不能只看状态码，要解析响应里的 `errors`。
- **Schema 变更管控**：用 `python manage.py graphql_schema --schema shop.schema.schema --out schema.graphql` 导出 SDL，提交到仓库；CI 里对比新旧 schema，发现删字段、改类型这类破坏性变更就让构建失败（graphql-inspector 等工具可以做这种检查）。
- **监控**：所有请求都打到 `/graphql`，按 URL 统计没有意义。要按 `operationName` 打点，记录每个 resolver 的耗时和 SQL 次数。

### 9.6 异步视图、缓存、后台任务与信号

- **异步视图**：ASGI 部署下 `async def` 视图不占用线程，适合调用外部 HTTP（例如大模型接口，见 9.10）。但 ORM 的异步接口（`aget()`、`acreate()`、`async for`）目前底层仍然是在线程里调同步驱动，`transaction.atomic()` 不能直接在异步代码里用，需要事务时把整段逻辑写成同步函数，再用 `sync_to_async` 调用。
- **在 WSGI 下用异步视图反而更慢**：每个请求都要临时建一个事件循环。要么整体切到 ASGI（`gunicorn -k uvicorn_worker.UvicornWorker`），要么继续用同步视图。
- **缓存**：Django 4.0 起内置 Redis 缓存后端（`django.core.cache.backends.redis.RedisCache`）。常用 `cache.get_or_set(key, func, timeout)`；缓存 key 带上版本号和租户；数据变更后在 `transaction.on_commit` 里删除缓存（穿透、击穿、雪崩的防护见 2.5）。整页缓存 `cache_page` 只适合匿名、不个性化的页面。
- **后台任务**：Django 6.0 内置了 Tasks 框架（`@task` 定义、`.enqueue()` 入队、`TASKS` 配置后端），但它只负责定义和入队，执行要靠外部 worker，内置的两个后端也只适合开发和测试。停在 5.2 的平台继续用 Celery（Broker 用 Redis 或 SQS），或者把事件发到 SQS / EventBridge，交给 Lambda 处理（见 9.7）。Celery 任务要设计成幂等的，并设置 `acks_late=True`、`task_reject_on_worker_lost=True`，worker 崩溃时消息才会重新投递。
- **信号的坑**：信号是隐式调用，代码里看不出谁在监听；`bulk_create`、`update()` 不触发 `save` 信号；接收方同步执行，抛异常会打断主流程。业务关键逻辑应该在 service 层显式调用，信号只用于审计、清缓存这类旁路动作。

### 9.7 部署到 AWS：Docker、ECS、Lambda ★★★

**进程模型**：Gunicorn 同步 worker 数一般取 `2 × CPU + 1`；IO 多时用 `gthread`（线程）；ASGI 用 `uvicorn_worker.UvicornWorker`（`uvicorn.workers` 已弃用）。Fargate 任务 1 vCPU 通常跑 2–3 个 worker。Gunicorn 会读取环境变量 `WEB_CONCURRENCY` 作为默认 worker 数，所以同一个镜像可以按任务规格调整。

```dockerfile
FROM python:3.13-slim AS build
COPY --from=ghcr.io/astral-sh/uv:latest /uv /usr/local/bin/uv
WORKDIR /app
ENV UV_COMPILE_BYTECODE=1 UV_LINK_MODE=copy
COPY pyproject.toml uv.lock ./
RUN uv sync --frozen --no-dev --no-install-project
COPY . .
RUN uv sync --frozen --no-dev

FROM python:3.13-slim
RUN useradd --create-home --uid 1000 app
WORKDIR /app
COPY --from=build --chown=app:app /app /app
ENV PATH="/app/.venv/bin:$PATH" PYTHONUNBUFFERED=1
USER app
EXPOSE 8000
CMD ["gunicorn", "config.wsgi:application", "--bind", "0.0.0.0:8000", "--timeout", "30", "--graceful-timeout", "25", "--access-logfile", "-"]
```

- 静态文件在 CI 里执行 `collectstatic` 上传到 S3，由 CloudFront 提供服务（`django-storages` + `STORAGES` 配置），不要放在镜像里由 Gunicorn 返回。
- `/healthz` 只检查进程存活，不查数据库（否则数据库一抖动，ALB 会把所有任务都判定为不健康）；`/readyz` 才检查数据库和缓存。

**ECS 任务定义（Fargate）**：

```json
{
  "family": "shop-api",
  "networkMode": "awsvpc",
  "requiresCompatibilities": ["FARGATE"],
  "cpu": "1024",
  "memory": "2048",
  "runtimePlatform": {"cpuArchitecture": "ARM64", "operatingSystemFamily": "LINUX"},
  "executionRoleArn": "arn:aws:iam::123456789012:role/shop-ecs-execution",
  "taskRoleArn": "arn:aws:iam::123456789012:role/shop-api-task",
  "containerDefinitions": [
    {
      "name": "api",
      "image": "123456789012.dkr.ecr.ap-southeast-1.amazonaws.com/shop-api:2026.11.17-3f2a1c",
      "portMappings": [{"containerPort": 8000, "protocol": "tcp"}],
      "environment": [
        {"name": "DJANGO_SETTINGS_MODULE", "value": "config.settings.prod"},
        {"name": "WEB_CONCURRENCY", "value": "3"}
      ],
      "secrets": [
        {"name": "DATABASE_URL", "valueFrom": "arn:aws:secretsmanager:ap-southeast-1:123456789012:secret:shop/db-url"},
        {"name": "DJANGO_SECRET_KEY", "valueFrom": "arn:aws:ssm:ap-southeast-1:123456789012:parameter/shop/secret-key"}
      ],
      "healthCheck": {
        "command": ["CMD-SHELL", "python -c \"import urllib.request; urllib.request.urlopen('http://127.0.0.1:8000/healthz', timeout=2)\""],
        "interval": 15,
        "timeout": 5,
        "retries": 3,
        "startPeriod": 30
      },
      "logConfiguration": {
        "logDriver": "awslogs",
        "options": {"awslogs-group": "/ecs/shop-api", "awslogs-region": "ap-southeast-1", "awslogs-stream-prefix": "api"}
      },
      "stopTimeout": 30
    }
  ]
}
```

- **两个角色别混**：`executionRoleArn` 给 ECS 代理用，负责拉 ECR 镜像、读 Secrets Manager、写日志；`taskRoleArn` 给应用代码用，访问 S3、SQS 等，按最小权限授权。
- **服务配置**：
  - ALB 目标组健康检查指向 `/healthz`，注销延迟从默认的 300 秒调到 30 秒左右，和 `stopTimeout`、Gunicorn 的 `--graceful-timeout` 对齐。停止任务时 ECS 先发 SIGTERM，Gunicorn 处理完在途请求再退出。
  - 开启部署断路器（`deploymentCircuitBreaker`，带 `rollback`），新版本起不来时自动回滚。
  - 扩缩容用目标跟踪策略，指标选 CPU 或每个目标的 ALB 请求数（`ALBRequestCountPerTarget`）；后台 worker 按 SQS 队列积压量扩缩。
  - 无状态的后台 worker 可以用 Fargate Spot 降本。
- **部署策略**：ECS 2025 年起原生支持蓝绿部署（后续又加了线性和金丝雀，2026-10 支持 VPC Lattice），可以配置生命周期钩子（用 Lambda 做冒烟测试、人工暂停审批）和 CloudWatch 告警自动回滚。ECS Express Mode（2025-11）只要提供镜像和两个 IAM 角色，就自动创建 Fargate 服务、HTTPS ALB 和扩缩容，但部署策略固定为金丝雀，负载均衡器也不能换。
- **排障**：`aws ecs execute-command --interactive --command "/bin/sh"` 进入运行中的容器（ECS Exec，任务角色需要 SSM 权限）；任务反复重启时，先看 `stoppedReason`（OOM、健康检查失败、镜像拉取失败），再看 CloudWatch Logs。
- **数据库迁移单独跑**：不要写在容器入口命令里，否则每个任务启动时都会执行，多个任务同时迁移会冲突。用一次性任务在部署前执行，并且迁移必须兼容旧代码（见 9.8）：

```bash
aws ecs run-task --cluster shop --launch-type FARGATE --task-definition shop-api:42 \
  --network-configuration 'awsvpcConfiguration={subnets=[subnet-0a1b],securityGroups=[sg-0c2d],assignPublicIp=DISABLED}' \
  --overrides '{"containerOverrides":[{"name":"api","command":["python","manage.py","migrate","--noinput"]}]}'
```

**Lambda 处理事件驱动任务**：
- **典型场景**：S3 上传后解析文件；SQS 消费（订单事件、文档入库）；EventBridge 定时任务（替代 cron）；DynamoDB Stream。
- **限制**：最长执行 15 分钟；内存 128 MB–10 GB，CPU 按内存比例分配；`/tmp` 最大 10 GB；容器镜像最大 10 GB。
- **冷启动优化**：把初始化代码（SDK 客户端、配置、模型加载）放在 handler 外面，同一个执行环境的后续调用会复用；用 SnapStart（Python 3.12+，只对发布的版本和别名生效，注意快照里的随机数种子和网络连接要在恢复后重新初始化）或预置并发。
- **SQS 触发**：开启 `ReportBatchItemFailures`，handler 返回 `batchItemFailures` 只重试失败的那几条，否则一条失败会导致整批重新投递；队列的可见性超时建议设为函数超时的 6 倍；配置死信队列；用事件源映射的 `MaximumConcurrency` 或函数的预留并发限制并发，保护下游的 RDS。
- **连数据库**：Lambda 并发一上来，连接数暴涨，要走 RDS Proxy。在 Lambda 里也能 `django.setup()` 复用 ORM，但打包体积大、冷启动慢，通常只让 Lambda 做轻量处理，或者回调内部 API。
- **2025–2026 新能力**：Durable Functions 用检查点支持多步流程、等待回调和人工审批（`python3.13` / `python3.14`）；Lambda Managed Instances 让函数跑在你账号里的 EC2 上，同一个执行环境可以并发处理多个请求（Python 用多进程实现），按 EC2 计费，适合稳定的大流量。

```python
import json
import logging
import os
import time

import boto3
from botocore.exceptions import ClientError

logger = logging.getLogger()
logger.setLevel(logging.INFO)

# 放在 handler 外：同一个执行环境的后续调用复用客户端和连接
idempotency = boto3.resource("dynamodb").Table(os.environ.get("IDEMPOTENCY_TABLE", "idempotency"))


def claim(key: str, ttl_seconds: int = 86400) -> bool:
    try:
        idempotency.put_item(
            Item={"pk": key, "expires_at": int(time.time()) + ttl_seconds},
            ConditionExpression="attribute_not_exists(pk)",
        )
        return True
    except ClientError as e:
        if e.response["Error"]["Code"] == "ConditionalCheckFailedException":
            return False
        raise


def release(key: str) -> None:
    idempotency.delete_item(Key={"pk": key})


def process(body: dict) -> None:
    """解析文档、切片、调用 embedding 服务、写入向量库"""


def handler(event, context):
    failures = []
    for record in event["Records"]:
        key = None
        try:
            body = json.loads(record["body"])
            key = f"doc:{body['doc_id']}:{body['version']}"
            if not claim(key):
                continue
            process(body)
        except Exception:
            logger.exception("record failed: %s", record["messageId"])
            if key is not None:
                release(key)
            failures.append({"itemIdentifier": record["messageId"]})
    return {"batchItemFailures": failures}
```

要点：幂等键用"业务 ID + 版本号"；先占位再处理，处理失败要释放占位，否则重试时会被误判为"已处理"而跳过；DynamoDB 表打开 TTL，让过期的占位记录自动删除。生产环境也可以直接用 Powertools for AWS Lambda 的幂等工具。

**ECS 和 Lambda 怎么选**：

| 场景 | 选择 | 理由 |
|---|---|---|
| Django 主站 / API，长期运行、有连接池和缓存 | ECS Fargate | 常驻进程，延迟稳定，不用操心冷启动 |
| 流量稳定、规模大，需要 GPU 或想用预留实例、Savings Plans 降本 | ECS on EC2 | 可以控制机型，单位成本低 |
| 事件触发、执行时间短、流量有波峰波谷（文件处理、消息消费、定时任务） | Lambda | 按调用计费、自动扩缩、没有闲置成本 |
| 多步流程（等待回调、人工审批） | Step Functions 或 Lambda Durable Functions | 流程状态由平台持久化，失败后从断点继续 |
| 执行超过 15 分钟的批处理 | ECS 任务（`run-task`）或 AWS Batch | 不受 Lambda 时长限制 |

### 9.8 平台重构与向后兼容 ★★★

- **绞杀者模式（Strangler Fig）**：不推倒重来。在入口层（ALB 规则、API Gateway、Nginx）按路径或请求头把流量逐步切给新服务；新旧系统并存，每次迁移一小块，随时能切回去。
- **接口兼容**：
  - REST：加字段可以，不能删字段、改字段含义或类型；需要破坏性修改时发新版本（9.4 的 `request.version` 分支），旧版本标记 `Deprecation` / `Sunset` 响应头，按调用方的访问日志确认迁移进度。
  - GraphQL：只做加法；旧字段加 `deprecation_reason`，统计字段级使用情况（按 `operationName` 和客户端版本），确认没人用了再删；schema 快照放进 CI 拦截破坏性变更（9.5）。
  - 用消费者驱动的契约测试（例如 Pact）或"录制线上请求回放对比"，证明重构前后的行为一致。
- **数据库变更：扩展 → 迁移 → 收缩（expand / migrate / contract）**，分多次发布完成：
  1. **扩展**：新增可空的列或新表（不加默认值、不锁表），旧代码完全不受影响。
  2. **双写**：新代码同时写新旧字段，读仍然读旧字段。
  3. **回填**：分批迁移历史数据（每批几千行，带限速，可中断可重跑）。
  4. **切读**：读新字段，用开关（Feature Flag）控制，可以随时切回去。
  5. **收缩**：确认没有代码再读写旧字段后，下一个版本再删旧列。
  - 原因：迁移先于新代码执行，而滚动或蓝绿发布期间新旧代码同时在线，**每一步迁移都必须兼容上一版代码**。PostgreSQL 上建索引用 `AddIndexConcurrently`（迁移要设置 `atomic = False`），避免锁表。
- **验证与发布**：影子流量（把请求复制一份给新服务，只比对结果、不返回给用户）→ 金丝雀（1% → 10% → 50% → 100%）→ 观察错误率、P99 延迟和业务指标 → 任何一步异常都能一键回滚。

```python
# shop/migrations/0008_backfill_order_amount_cents.py
from django.db import migrations
from django.db.models import F, IntegerField
from django.db.models.functions import Cast

BATCH = 2000


def backfill(apps, schema_editor):
    Order = apps.get_model("shop", "Order")
    last_id = 0
    while True:
        ids = list(
            Order.objects.filter(id__gt=last_id, amount_cents__isnull=True)
            .order_by("id")
            .values_list("id", flat=True)[:BATCH]
        )
        if not ids:
            break
        Order.objects.filter(id__in=ids).update(amount_cents=Cast(F("amount") * 100, IntegerField()))
        last_id = ids[-1]


class Migration(migrations.Migration):
    # 每批单独提交：中途失败可以直接重跑，也不会产生一个锁住全表的长事务
    atomic = False

    dependencies = [("shop", "0007_order_amount_cents")]

    operations = [migrations.RunPython(backfill, migrations.RunPython.noop)]
```

### 9.9 Python 与 Django 升级实战 ★★★

**总体路线**：Python 和 Django 交替升级，每次只跳一级，每一跳都单独发布、观察、可回滚。Django 4.2 同时支持 Python 3.8–3.12，是很好的中转站：

```text
Python 3.8 + Django 3.2
  → Python 3.8 + Django 4.2      （先在旧 Python 上升 Django，修掉 3.2→4.0→4.1→4.2 的弃用项）
  → Python 3.12 + Django 4.2     （换运行时；C 扩展依赖在这一步最容易出问题）
  → Python 3.12 + Django 5.2 LTS （第三方上限以 `04-Agent架构/11-外部事实出处.md` §21 为准，不要把 graphene-django 3.2.3 说成 `Django<6`）
  → Python 3.13 + Django 5.2     （可选，Lambda / 镜像同步切换）
```

**步骤**：

1. **盘点依赖**：列出直接和间接依赖，查每个包对目标 Python 版本的支持，以及有没有对应的 wheel（`psycopg2`、`numpy`、`lxml`、`cryptography` 这类 C 扩展最容易卡住）。先不改环境，在目标版本下解析一遍依赖，看哪些包装不上；已经停止维护的包要找替代品。
2. **建立测试安全网**：核心链路补集成测试；导出 GraphQL schema 快照和 REST 契约；把线上流量录制下来回放对比；CI 同时跑新旧两套版本组合。
3. **自动化改写代码**：`pyupgrade`（语法升级）、`django-upgrade`（替换 Django 旧 API）、`ruff` 的 `UP` 规则。
4. **把弃用警告变成错误**：在测试里把 `DeprecationWarning` 设成 error，每一跳先清零警告再升级下一跳。
5. **切换运行时**：基础镜像换成新版本的 tag，生成新的 ECS 任务定义版本，蓝绿或金丝雀发布；Lambda 先在新版本上更新运行时，再用别名切流量。
6. **观察与回滚**：对比升级前后的错误率、P99 延迟、内存、CPU、Celery 任务失败率；保留旧镜像和旧任务定义版本，出问题直接切回去。

```bash
uv pip compile pyproject.toml --python-version 3.12 -o /tmp/requirements-py312.txt
git ls-files -z '*.py' | xargs -0 pyupgrade --py312-plus
git ls-files -z '*.py' | xargs -0 django-upgrade --target-version 5.2
ruff check --select UP --fix .
python -W error::DeprecationWarning -m pytest -q
```

```toml
[tool.pytest.ini_options]
DJANGO_SETTINGS_MODULE = "config.settings.test"
filterwarnings = [
    "error::DeprecationWarning",
    "error::PendingDeprecationWarning",
    "ignore::DeprecationWarning:graphene_django.*",
]
```

```python
# noxfile.py：CI 里并行跑新旧版本组合
import nox


@nox.session(python=["3.8", "3.12", "3.13"])
@nox.parametrize("django", ["4.2", "5.2"])
def tests(session, django):
    if session.python == "3.8" and django == "5.2":
        session.skip("Django 5.2 不支持 Python 3.8")
    session.install(f"django~={django}.0", "-r", "requirements/test.txt")
    session.run("pytest", "-q")
```

**升级时最常见的破坏性变更**：

| 版本 | 变化 | 处理 |
|---|---|---|
| Python 3.10 | `collections.Mapping` 等 ABC 别名移除；asyncio 高层 API 去掉 `loop=` 参数 | 改用 `collections.abc`；删掉 `loop=` |
| Python 3.11 | `@asyncio.coroutine` 移除 | 改成 `async def` |
| Python 3.12 | `distutils`、`imp`、`asynchat` / `asyncore` 移除；`unittest` 的 `assertEquals` 等别名移除；`datetime.utcnow()` 弃用；venv 默认不再预装 setuptools | 改用 `setuptools` / `importlib`；`datetime.now(timezone.utc)`；构建依赖显式声明 |
| Python 3.13 | `cgi`、`crypt`、`telnetlib`、`imghdr`、`pipes` 等"老旧电池"（PEP 594）和 `lib2to3` 移除 | 找替代库（例如 `multipart` 解析表单） |
| Python 3.14 | 注解延迟求值（PEP 649）；Linux 上 `multiprocessing` 默认启动方式从 `fork` 改为 `forkserver`；没有事件循环时 `asyncio.get_event_loop()` 直接报错 | 运行时读 `__annotations__` 的代码改用 `annotationlib`；依赖 fork 继承全局状态的代码要显式传参；改用 `asyncio.run()` |
| Django 4.0 | `django.conf.urls.url()`、`ugettext*`、`force_text` 移除；默认时区实现改为 `zoneinfo`；`CSRF_TRUSTED_ORIGINS` 必须带协议 | `re_path` / `path`；`gettext`；`force_str`；`https://` 前缀 |
| Django 5.0 | 不再支持 `pytz`；`USE_TZ` 默认改为 `True`；移除 `USE_L10N` 设置和 `timezone.utc` | 检查时间相关代码和测试；`datetime.timezone.utc` |
| Django 5.1 | `index_together` 移除；`DEFAULT_FILE_STORAGE` / `STATICFILES_STORAGE` 移除 | 改用 `Meta.indexes`、`STORAGES` |
| Django 6.0 | 要求 Python ≥3.12；`DEFAULT_AUTO_FIELD` 默认改为 `BigAutoField`；`Model.save()` 不再接受位置参数 | 显式设置 `DEFAULT_AUTO_FIELD`，避免误生成主键类型迁移；`save()` 参数改成关键字形式 |

- **升级前后的数据对比**：同一批请求在新旧环境各跑一遍，对比响应、SQL 次数和耗时；时间、浮点、排序这类结果最容易出现细微差异。
- **AI 辅助升级**（2026 年面试的加分项）：用编码 Agent 批量执行 codemod、修复测试、整理每个依赖的变更日志，但每一步都要有测试兜底，并且人工审查差异。

### 9.10 在 Django 里接入大模型能力

存量 Django 平台加 AI 功能很常见：智能客服、文档问答、报表解读。思路是：**慢的、耗资源的部分放到推理服务或模型网关里（第 26 节），Django 只做鉴权、组装上下文和转发流式结果**。

```python
import json

import httpx
from django.http import JsonResponse, StreamingHttpResponse
from django.views.decorators.http import require_POST

llm = httpx.AsyncClient(base_url="http://llm-gateway:8000/v1", timeout=httpx.Timeout(60, connect=5))


@require_POST
async def chat_stream(request):
    user = await request.auser()
    if not user.is_authenticated:
        return JsonResponse({"error": "unauthenticated"}, status=401)
    question = json.loads(request.body)["message"]

    async def events():
        payload = {"model": "qwen3.8-27b", "stream": True, "messages": [{"role": "user", "content": question}]}
        async with llm.stream("POST", "/chat/completions", json=payload) as resp:
            async for line in resp.aiter_lines():
                if line.startswith("data: "):
                    yield f"{line}\n\n"

    response = StreamingHttpResponse(events(), content_type="text/event-stream")
    response["Cache-Control"] = "no-cache"
    response["X-Accel-Buffering"] = "no"
    return response
```

- 必须用 ASGI 部署（Uvicorn），异步生成器才能逐块发出；在 WSGI 下 Django 会先把整个异步迭代器读完，流式就失效了。
- `request.auser()`（Django 5.0+）是异步获取当前用户的方式；在异步视图里直接访问 `request.user` 会触发同步的会话查询。
- 向量检索可以直接用 PostgreSQL + pgvector（第 3 节），pgvector 的 Python 包提供了 Django 集成（`VectorField`、`HnswIndex`、`CosineDistance`），和业务数据放在同一个库里，权限过滤和事务更简单。
- 文档入库、批量 embedding 这类慢任务走 SQS + Lambda 或 Celery（9.7），不要在请求里同步执行。

**面试题**

1. **`select_related` 和 `prefetch_related` 的区别？分别什么时候用？** 前者用 JOIN，一条 SQL，适合正向外键和一对一；后者对每个关系额外执行一条 `IN` 查询，在 Python 里拼装，适合反向外键和多对多。两者可以组合使用：`Prefetch("items", queryset=OrderItem.objects.select_related("product"))`。
2. **线上接口很慢，怀疑是 N+1，怎么确认和修复？** 用 django-debug-toolbar 或 APM 看单个请求的 SQL 次数，或者在测试里用 `assertNumQueries` 复现；修复方法是在视图的 `get_queryset` 里预加载，序列化器只负责展示；修完后用测试锁死查询次数，防止回退。Django 6.1 还可以用 `FETCH_RAISE` 让隐式查询直接报错。
3. **为什么发消息要放在 `transaction.on_commit` 里？** 事务内直接发消息，如果之后回滚，消息已经发出，下游会处理一条不存在的订单；就算没有回滚，消费者也可能比事务提交更早收到消息，查不到数据。`on_commit` 保证只在提交成功后才执行。更高的可靠性要求可以用本地消息表（Outbox）。
4. **高并发下扣库存怎么防止超卖？** 条件更新 `filter(stock__gte=n).update(stock=F("stock") - n)`，一条 SQL 完成检查和扣减，看受影响行数判断成功与否；或者 `select_for_update()` 行锁（注意锁顺序，避免死锁）；热点商品用 Redis 预扣，再异步落库。
5. **graphene-django 是怎么把 Django 模型变成 GraphQL 类型的？用到了哪些反射机制？** 按 9.5 的五步讲：元类加 `__init_subclass__` 读取内部 `Meta` → 通过 `model._meta` 拿到字段 → `singledispatch` 按字段类型转换 → 注册表延迟解析关联类型 → `getattr` 查找 `resolve_*`，找不到就用默认 resolver 取属性。最好能现场写出 9.5 的简化版。
6. **GraphQL 接口怎么防止被恶意查询拖垮？** 深度限制、列表长度上限、复杂度或耗时限流、生产环境关闭自省、持久化查询白名单；resolver 里预加载，避免一个查询放大成成百上千条 SQL；按 `operationName` 做监控和告警。
7. **公司要把 REST 接口迁到 GraphQL（或者反过来），怎么做才能不影响现有调用方？** 两套接口共存，底层复用同一套 service 和 `get_queryset`；新功能只在新接口上开发；旧接口冻结并统计调用方，逐个推动迁移；用契约测试和流量回放证明两边结果一致；全部迁完之后再下线旧接口，下线前先返回 `Deprecation` 响应头给调用方预警。
8. **ECS Fargate、ECS on EC2、Lambda 怎么选？** 见 9.7 的表：长期运行的 Web 服务用 Fargate；需要特殊机型、规模大想压低成本用 EC2；事件驱动、短时、流量起伏大用 Lambda；超过 15 分钟的任务用 ECS 任务或 Batch。
9. **ECS 扩容后 RDS 连接数被打满，怎么办？** 先算总连接数：任务数 × worker 数 × 每个 worker 的连接数；短期调小 `CONN_MAX_AGE` 或 worker 数、限制扩容上限；根本办法是加 RDS Proxy 或 PgBouncer；Lambda 侧用预留并发限制。
10. **SQS 触发的 Lambda，一批 10 条消息里有 1 条处理失败，会发生什么？怎么避免重复处理？** 默认整批重试，已经成功的 9 条也会被重复处理。开启 `ReportBatchItemFailures` 只返回失败的那条；处理逻辑做幂等（9.7 的 DynamoDB 条件写入）；多次失败的消息进入死信队列，配告警。
11. **平台要从 Python 3.8 + Django 3.2 升级，你会怎么做？** 讲 9.9 的路线和六个步骤：盘点依赖 → 测试安全网 → 自动化改写 → 弃用警告清零 → 运行时切换并灰度 → 观察指标、可回滚。要主动说出 Django 4.2 是中转站。不要说 graphene-django 3.2.3 把 Django 限制在 6 以下；PyPI 上这一版是 `Django>=3.2`。
12. **为什么不直接升级到最新的 Django 6.1？** 先逐个确认 DRF、Celery、django-storages 和 GraphQL 库，不要凭记忆说 graphene-django 不支持 Django 6。5.2 LTS 的延长支持写到 2028-04，见 `04-Agent架构/11-外部事实出处.md` §21。6.1 的支持截止月没有在那一节打开，不要报 2027-12。对平台型系统，LTS 的维护成本通常更低；等依赖都核对过，再评估是否升到下一个版本。
13. **数据库迁移怎么做到零停机？** 用扩展 → 迁移 → 收缩分多次发布；每个迁移都要兼容上一版代码；大表回填分批进行，并设置 `atomic = False`；PostgreSQL 建索引用 `CONCURRENTLY`；迁移用一次性任务在部署前执行，不放在容器入口命令里。
14. **Django 在 ASGI 下用 `async def` 视图，一定更快吗？** 不一定。ORM 的异步接口底层仍在线程里执行；链路上只要有同步中间件，每个请求都会多几次线程切换。异步的收益主要在调用外部 HTTP（例如大模型、第三方接口）和长连接流式场景；纯 CRUD 用同步视图配合足够的 worker 就够了。

### 9.11 面试前突袭：按这份 JD 逐条过 ★★★

> 用法：面试前一天按顺序过一遍。先背下面的速记卡，再做自测题（先遮住答案说出声，再展开核对），最后准备项目故事、自我介绍和反问。题目按 JD 的职责和要求排列；9.1–9.10 和其他章节已经展开的内容，这里只给要点和章节号。

**一、考前速记卡**

| 类别 | 要背下来的数字和结论 |
|---|---|
| 版本 | Django 5.2 LTS 延长支持到 2028-04。6.1 的支持截止月待核。graphene-django 3.2.3 在 PyPI 上是 `Django>=3.2`，没有 `Django<6`。DRF 3.18.0 去掉 4.2、5.0、5.1 并加入 6.1，没有逐条写仍支持 5.2 和 6.0。出处在 `04-Agent架构/11-外部事实出处.md` §21 |
| Lambda | 最长 15 分钟；内存 128 MB–10 GB；同步调用的请求和响应各 6 MB；默认每个区域 1000 并发，单个函数每 10 秒最多新增 1000 个执行环境；异步调用失败默认再重试 2 次 |
| SQS + Lambda | 可见性超时至少是函数超时的 6 倍；超过 `maxReceiveCount` 进死信队列；开启 `ReportBatchItemFailures` |
| API Gateway | 账号级默认 10,000 RPS、突发 5,000；REST API 集成超时默认上限 29 秒（区域 / 私有 API 可以申请提高），HTTP API 30 秒；请求体最大 10 MB；Lambda 授权器的结果默认缓存 300 秒 |
| ECS / ALB | ALB 注销延迟默认 300 秒、空闲超时默认 60 秒；ECS `stopTimeout` 默认 30 秒（Fargate 最大 120 秒）；Fargate 临时存储默认 20 GiB、最大 200 GiB；退出码 137 表示被 SIGKILL，多半是 OOM |
| Gunicorn | 同步 worker 数约 `2 × CPU + 1`；同时在处理的请求数 ≈ QPS × 平均耗时（利特尔法则）；`keepalive` 要大于 ALB 空闲超时 |
| graphene | `RELAY_CONNECTION_MAX_LIMIT` 默认 100；字段名默认自动转成 camelCase；`ATOMIC_MUTATIONS = True` 让每个 mutation 请求在事务里执行 |

**二、按 JD 模块自测**

**A. Python 3.8+ 与反射（JD："精通 Python 3.8+，了解反射机制，方便快速掌握 graphene-django 的架构原理"）**

**1.** 3.8 以后你用过哪些新特性？平台从 3.8 升上来以后，哪些写法能用上？

<details><summary>答案</summary>

- 3.8：海象运算符 `:=`、仅限位置参数 `/`、f-string 的 `=` 调试写法、`functools.cached_property`、`typing` 里的 `Literal` / `Final` / `TypedDict` / `Protocol`。
- 3.9：内置泛型 `list[int]`、字典合并 `|`、`str.removeprefix()`、`zoneinfo`。3.10：`match` 结构化模式匹配、`X | Y` 联合类型。3.11：异常组 `ExceptionGroup` 与 `except*`、`asyncio.TaskGroup`、`tomllib`，CPython 平均提速约 25%。3.12：泛型新语法 `def f[T](x: T)`、`@override`。3.13：实验性的 free-threaded 构建和 JIT。3.14：注解延迟求值、t-string、free-threaded 转为官方支持（仍是可选构建）。
- 注意：在 3.8 上写 `def f(x: list[int])` 会在定义时报 `TypeError`，要么加 `from __future__ import annotations`，要么用 `typing.List`。所以升级前的代码里大量出现 `List` / `Dict` / `Optional`，升级后可以用 `pyupgrade` 批量改写（9.9）。

```python
from functools import cached_property


def clamp(value, /, low=0, high=100, *, strict=False):
    if strict and not low <= value <= high:
        raise ValueError(f"{value=} 超出范围")
    return max(low, min(high, value))


class Report:
    def __init__(self, rows: list[dict]):
        self.rows = rows

    @cached_property
    def total(self) -> int:
        return sum(r["amount"] for r in self.rows)


def classify(event: dict) -> str:
    match event:
        case {"type": "order", "status": "paid" | "shipped"}:
            return "fulfil"
        case {"type": "order", "items": [_, *_] as items} if len(items) > 10:
            return "bulk"
        case {"type": str(kind)}:
            return f"other:{kind}"
        case _:
            return "invalid"


def validate_all(rows: list[dict]) -> None:
    errors = [ValueError(f"row {i}: amount < 0") for i, r in enumerate(rows) if r["amount"] < 0]
    if errors:
        raise ExceptionGroup("invalid rows", errors)


rows = [{"amount": 30}, {"amount": -5}, {"amount": -1}]
if (n := len(rows)) > 2:
    print(f"{n=}")                                                   # n=3
print(clamp(150), clamp(-3, low=1))                                  # 100 1
report = Report(rows)
print(report.total, "total" in report.__dict__)                      # 24 True
print(classify({"type": "order", "status": "paid"}), classify({"type": "refund"}))  # fulfil other:refund
try:
    validate_all(rows)
except* ValueError as group:
    print(len(group.exceptions))                                     # 2
```

`cached_property` 第一次访问后把结果写进实例的 `__dict__`，之后直接取值，不再调用函数；3.12 去掉了它内部的锁，多线程下可能被重复计算一次。
</details>

**2.** `getattr`、`__getattr__`、`__getattribute__`、描述符分别是什么？Django 模型的字段访问是怎么实现的？

<details><summary>答案</summary>

- `getattr(obj, name, default)` 是内置函数，按字符串名字取属性，是反射的入口；对应的还有 `setattr`、`hasattr`、`delattr`。
- 属性查找顺序：类型 MRO 上的**数据描述符**（定义了 `__set__` 或 `__delete__`）→ 实例的 `__dict__` → **非数据描述符**（只有 `__get__`，例如普通函数）和普通类属性 → 都找不到时才调用 `__getattr__`。`__getattribute__` 是每次访问属性都会经过的总入口，重写它很容易无限递归，一般不碰。
- Django 的普通字段是非数据描述符 `DeferredAttribute`：值已经在实例 `__dict__` 里就直接返回；被 `defer()` / `only()` 排除的字段第一次访问时才补查数据库。外键是数据描述符 `ForwardManyToOneDescriptor`，负责查询并缓存关联对象；反向关系 `order.items` 由 `ReverseManyToOneDescriptor` 返回一个关联管理器。
- 这些描述符是 `ModelBase.__new__` 在创建模型类时，通过每个字段的 `contribute_to_class()` 装到类上的。

```python
class DeferredField:
    """模仿 Django 的 DeferredAttribute：值已经在实例 __dict__ 里时，不会再进入 __get__"""

    def __set_name__(self, owner, name):
        self.name = name

    def __get__(self, instance, owner):
        if instance is None:
            return self
        print(f"SELECT {self.name} FROM {owner.__name__.lower()} WHERE id = {instance.pk}")
        instance.__dict__[self.name] = f"<{self.name} of #{instance.pk}>"
        return instance.__dict__[self.name]


class Order:
    note = DeferredField()

    def __init__(self, pk):
        self.pk = pk


order = Order(7)
print(order.note)                              # 先输出 SELECT note FROM order WHERE id = 7，再输出 <note of #7>
print(order.note)                              # 只输出 <note of #7>：实例 __dict__ 优先于非数据描述符
print(isinstance(Order.note, DeferredField))   # True：通过类访问拿到的是描述符本身
```
</details>

**3.** Django 是怎么把 settings 里的字符串（`MIDDLEWARE`、`AUTHENTICATION_BACKENDS`、DRF 的 `DEFAULT_RENDERER_CLASSES`）变成对象的？写一个按配置加载事件处理函数的插件加载器。

<details><summary>答案</summary>

`importlib.import_module()` 导入模块，再用 `getattr()` 取出类或函数，这就是 `django.utils.module_loading.import_string`。反射加载的风险是路径拼错或签名不对，要到运行时才报错，所以要在启动时就全部加载并校验签名（可以注册成 Django 的系统检查 `django.core.checks.register`），而不是等第一条消息进来才失败。

```python
import importlib
import inspect
import sys
import types
from collections.abc import Callable


def import_string(dotted_path: str):
    module_path, _, attr = dotted_path.rpartition(".")
    module = importlib.import_module(module_path)
    try:
        return getattr(module, attr)
    except AttributeError as e:
        raise ImportError(f"{module_path} 里没有 {attr}") from e


def load_handlers(paths: list[str]) -> dict[str, Callable]:
    handlers = {}
    for path in paths:
        func = import_string(path)
        params = list(inspect.signature(func).parameters)
        if params[:1] != ["event"]:
            raise TypeError(f"{path} 的第一个参数必须是 event，实际是 {params[:3]}")
        handlers[getattr(func, "event_type", func.__name__)] = func
    return handlers


plugins = types.ModuleType("plugins")
exec(
    "def on_order_paid(event, *, retry=0):\n"
    "    return f\"paid {event['id']}\"\n"
    "on_order_paid.event_type = 'order.paid'\n",
    plugins.__dict__,
)
sys.modules["plugins"] = plugins

handlers = load_handlers(["plugins.on_order_paid"])
print(handlers["order.paid"]({"id": 7}))       # paid 7
try:
    load_handlers(["json.dumps"])
except TypeError as e:
    print(e)                                   # json.dumps 的第一个参数必须是 event，实际是 ['obj', 'skipkeys', 'ensure_ascii']
```
</details>

**4.** 元类、`__init_subclass__`、类装饰器怎么选？Django、DRF、graphene 各用了哪一种？

<details><summary>答案</summary>

- **类装饰器**：类创建完再加工，最简单；但子类不会自动继承这层处理。
- **`__init_subclass__`**（3.6+）：每定义一个子类，父类就收到一次回调，可以读取子类属性、做注册，子类自动生效。graphene 的 `SubclassWithMeta` 就是用它读取内部 `Meta`（9.5）。
- **元类**：能在类创建之前改写属性字典，能力最强；但两个基类的元类不同时不能直接多继承（元类冲突）。Django 的 `ModelBase` 要在类创建前把字段从属性字典里取出来交给 `contribute_to_class`，还要生成 `_meta`、默认管理器 `objects` 和 `DoesNotExist` 异常类，所以用元类。DRF 的 `SerializerMetaclass` 也用元类，把声明的字段收集到 `_declared_fields`。
- 原则：能用 `__init_subclass__` 就不用元类。
</details>

**5.** graphene 的 `resolve_my_orders(root, info, first)` 里，`root` 和 `info` 是什么？参数名是怎么对上的？

<details><summary>答案</summary>

- `root` 是父对象：`OrderType.resolve_amount` 的 `root` 是一个 `Order` 实例；根 `Query` 上的 `root` 来自 `GraphQLView.get_root_value()`，默认是 `None`。
- `info` 是 `GraphQLResolveInfo`：`info.context` 是 Django 的 `request`（用户、租户都从这里取），另外还有 `info.field_name`、`info.parent_type`、`info.operation`、`info.variable_values`。
- graphene 默认 `auto_camelcase=True`：Python 里的 `my_orders` 在 schema 里叫 `myOrders`；执行时 graphene 把客户端传来的参数按 Python 名字作为关键字参数传给 resolver。
- 坑：客户端没传、声明里也没有 `default_value` 的可选参数，不会出现在关键字参数里，resolver 签名没有默认值就会抛 `TypeError`。所以要么声明 `default_value`（9.5 的 `first`），要么在 resolver 签名里写默认值。
</details>

**6.** 平台升到 Python 3.14 以后，一些用反射读取注解的代码出了问题，为什么？

<details><summary>答案</summary>

3.14 实现了注解延迟求值（PEP 649 / 749）：函数和类的注解不再在定义时求值，而是第一次访问时才计算。影响：

- 直接从 `cls.__dict__["__annotations__"]` 读注解的代码可能拿不到。
- 注解里可以直接引用后面才定义的名字，不用再加引号；但读取时如果这个名字仍然未定义，会抛 `NameError`。

改用 `annotationlib.get_annotations()`（`format=Format.FORWARDREF` 可以容忍未定义的名字）或 `inspect.get_annotations()`。自己写的序列化、依赖注入、ORM 映射这类"读注解"的反射代码，都要在 3.14 上跑一遍测试。
</details>

**7.** 线程、进程、asyncio 什么时候用？依赖和多版本怎么管理？

<details><summary>答案</summary>

IO 密集用 asyncio 或线程；CPU 密集用多进程，或者用会释放 GIL 的 C 扩展（NumPy、PyTorch）；asyncio 里不能调用阻塞函数（1.4、1.5）。依赖管理用 uv：`pyproject.toml` 声明、`uv.lock` 锁定，CI 里用 `uv sync --frozen`，`uv python install 3.12` 管理多个解释器版本（11.1）；多版本测试矩阵见 9.9 的 noxfile。
</details>

**B. Django 后端（JD："使用 Python 和 Django 开发高性能、可扩展的 API"）**

**8.** Django 怎么防 CSRF、XSS、SQL 注入？生产环境要做哪些安全配置？

<details><summary>答案</summary>

- **CSRF**：`CsrfViewMiddleware` 比对 Cookie 里的 token 和表单字段或 `X-CSRFToken` 请求头，HTTPS 下还校验 `Origin` / `Referer` 是否可信（`CSRF_TRUSTED_ORIGINS`）。只用 Bearer Token、完全不用 Cookie 认证的接口才可以免 CSRF（9.5）。
- **XSS**：模板默认自动转义；`|safe`、`mark_safe` 和手工拼 HTML 都是风险点，拼 HTML 用 `format_html`。前后端分离时由前端负责转义，后端再加 CSP（Django 6.0 内置，5.2 用 django-csp）。
- **SQL 注入**：ORM 默认参数化；`raw()` / `cursor.execute()` 用 `%s` 占位符传参，绝不用 f-string 拼 SQL；尽量不用 `extra()`。动态排序字段要做白名单：`order_by(request.GET["sort"])` 虽然不会注入，但可以按 `user__password` 这类敏感字段排序，通过结果顺序泄露信息。
- **CORS**：django-cors-headers 配白名单；允许携带凭证时不能用通配符。
- **密钥与 Host**：`SECRET_KEY` 从 Secrets Manager 注入，轮换用 `SECRET_KEY_FALLBACKS`（4.1+）；`ALLOWED_HOSTS` 防 Host 头攻击，因为密码重置邮件里的链接用的就是请求的 Host。

```python
# config/settings/prod.py
import os

from .base import *  # noqa: F403

DEBUG = False
SECRET_KEY = os.environ["DJANGO_SECRET_KEY"]
# 轮换期间，旧 key 签发的会话和密码重置链接仍然有效
SECRET_KEY_FALLBACKS = [key for key in [os.environ.get("DJANGO_SECRET_KEY_PREVIOUS")] if key]
ALLOWED_HOSTS = ["api.example.com"]
CSRF_TRUSTED_ORIGINS = ["https://app.example.com"]

# TLS 在 ALB 上终止，Django 靠 ALB 设置的 X-Forwarded-Proto 判断原始请求是不是 HTTPS
SECURE_PROXY_SSL_HEADER = ("HTTP_X_FORWARDED_PROTO", "https")
SECURE_SSL_REDIRECT = True
SECURE_HSTS_SECONDS = 31536000
SECURE_HSTS_INCLUDE_SUBDOMAINS = True
SESSION_COOKIE_SECURE = True
CSRF_COOKIE_SECURE = True

CORS_ALLOWED_ORIGINS = ["https://app.example.com"]
```

上线前跑 `python manage.py check --deploy`。按上面的配置，只剩一条 `security.W021`，提醒是否开启 HSTS 预加载；预加载列表一旦提交很难撤回，确认全部子域名都支持 HTTPS 以后再开。
</details>

**9.** Django 部署到 ECS 以后，ALB 健康检查一直失败，日志里全是 `Invalid HTTP_HOST header` 和 400，为什么？

<details><summary>答案</summary>

ALB 健康检查请求的 Host 头是任务的私有 IP 和端口，不在 `ALLOWED_HOSTS` 里。`CommonMiddleware` 调用 `request.get_host()` 时抛出 `DisallowedHost`，返回 400。如果开了 `SECURE_SSL_REDIRECT`，走 HTTP 的健康检查还会收到 301，同样被判为不健康。

修复：把健康检查中间件放在 `MIDDLEWARE` 第一位，在任何校验 Host 或做重定向的中间件之前直接返回。另一种做法是启动时从 ECS 任务元数据端点（环境变量 `ECS_CONTAINER_METADATA_URI_V4`）读出私有 IP，加进 `ALLOWED_HOSTS`。不要为了省事写 `ALLOWED_HOSTS = ["*"]`。

```python
# config/middleware.py
from django.http import HttpResponse


class HealthCheckMiddleware:
    """必须放在 MIDDLEWARE 第一位：ALB 健康检查的 Host 是任务私有 IP，不在 ALLOWED_HOSTS 里"""

    def __init__(self, get_response):
        self.get_response = get_response

    def __call__(self, request):
        if request.path == "/healthz":
            return HttpResponse("ok", content_type="text/plain")
        return self.get_response(request)
```
</details>

**10.** 读写分离怎么做？有哪些坑？

<details><summary>答案</summary>

`DATABASES` 里配置主库 `default` 和只读副本，`DATABASE_ROUTERS = ["config.db_router.PrimaryReplicaRouter"]`。测试环境给副本配置 `"TEST": {"MIRROR": "default"}`，让副本指向测试主库。

```python
# config/db_router.py
import random


class PrimaryReplicaRouter:
    replicas = ("replica",)

    def db_for_read(self, model, **hints):
        return random.choice(self.replicas)

    def db_for_write(self, model, **hints):
        return "default"

    def allow_relation(self, obj1, obj2, **hints):
        return True

    def allow_migrate(self, db, app_label, model_name=None, **hints):
        return db == "default"
```

坑：
- **主从延迟**导致"刚写完就读不到"：写后马上读的地方显式 `.using("default")`；或者请求里发生过写操作后，这个请求剩下的读都走主库（在中间件里打标记）。
- **事务里的读也会按路由走副本**，Django 不会自动切到主库；`select_for_update()` 必须显式在主库执行。
- 迁移只在主库执行（`allow_migrate`）；Aurora 可以直接用读终端节点做副本的负载均衡。
</details>

**11.** 一个接口的 P99 从 200ms 涨到 2 秒，怎么定位？

<details><summary>答案</summary>

1. **先看范围**：所有接口都慢还是只有一个；同一时间有没有发布、流量突增、依赖告警。
2. **用链路追踪拆耗时**：SQL、外部 HTTP、序列化、排队各占多少。
3. **数据库**：单个请求的 SQL 次数是否突增（N+1 回归）；PostgreSQL 用 `pg_stat_statements` 找慢 SQL，`EXPLAIN (ANALYZE, BUFFERS)` 看执行计划；`pg_stat_activity` 看锁等待和 `idle in transaction`（长事务）。
4. **连接**：连接池或 RDS 连接数打满，请求在等连接。
5. **worker 饱和**：Gunicorn worker 全忙，请求在队列里排队。ALB 的 `TargetResponseTime` 上升而应用内记录的耗时不变，就是在排队；`py-spy dump` 看 worker 卡在哪里。
6. **资源**：ECS 任务 CPU 打满被限流、内存接近上限、GC 频繁。
</details>

**12.** 大表的列表接口和导出接口怎么做？

<details><summary>答案</summary>

- 列表用游标分页（按 `(created_at, id)` 做 keyset），不用 `OFFSET` 深翻页，也不做 `COUNT(*)`（9.4 的 `CursorPagination`）。
- 导出用 `values_list(...).iterator(chunk_size=2000)` 加 `StreamingHttpResponse`，边查边写 CSV，内存占用不随数据量增长。
- 更大的导出改成异步任务：生成文件放到 S3，返回预签名下载链接。
- PostgreSQL 上 `.iterator()` 用服务端游标，经过 PgBouncer 事务池时要设置 `DISABLE_SERVER_SIDE_CURSORS`（9.3）。
</details>

**13.** FBV、CBV，以及 DRF 的 `APIView` / `GenericAPIView` / `ViewSet` 怎么选？

<details><summary>答案</summary>

一次性的简单接口用 FBV（DRF 里是 `@api_view`）；有复用需求用 CBV。DRF 的层次是：`APIView`（认证、权限、限流、内容协商）→ `GenericAPIView`（`get_queryset`、`get_object`、分页、过滤）→ 各种 mixin → `ViewSet` 加 Router（一组标准增删改查）。非标准动作用 `@action(detail=True, methods=["post"])`。原则：资源型 CRUD 用 ViewSet，流程型接口（下单、支付回调）用 `APIView`；业务逻辑放在 service 层（9.3 的 `place_order`），视图只处理参数、权限和响应格式。
</details>

**C. GraphQL / graphene-django（JD："Django + GraphQL"）**

**14.** graphene-django 的分页、过滤、权限、错误处理、事务分别怎么做？

<details><summary>答案</summary>

- **分页**：简单场景用 `first` 参数加切片（9.5 的 `my_orders`）；标准做法是 Relay：类型声明 `interfaces = (relay.Node,)`，字段用 `DjangoConnectionField`，客户端用 `first` / `after` 游标翻页，`RELAY_CONNECTION_MAX_LIMIT`（默认 100）限制单页大小。如果自己给 Connection 加了 `totalCount`，每次都要做 `COUNT(*)`，大表慎用。
- **过滤**：`DjangoFilterConnectionField`，配合 django-filter 的 `filter_fields` 或 `filterset_class`。
- **权限**：在根 resolver 或 `get_queryset` 里按 `info.context.user` 过滤（注意 9.5 说的外键逐条查询问题）；字段级权限写在对应字段的 resolver 里；mutation 开头统一调用 `require_user`。
- **错误**：GraphQL 是"部分成功"语义：某个字段出错，`errors` 里记一条，其他字段照常返回，出错的可空字段为 `null`；非空字段出错时，`null` 会向上传播到最近的可空父字段。业务错误带上 `extensions.code`，监控要解析响应里的 `errors`（HTTP 状态码通常还是 200）。
- **事务**：`GRAPHENE = {"ATOMIC_MUTATIONS": True}` 让每个 mutation 请求在一个事务里执行。
</details>

**15.** 已经有一套 DRF 序列化器，GraphQL 的 mutation 想复用它的校验逻辑，怎么办？

<details><summary>答案</summary>

graphene-django 提供 `SerializerMutation`（`graphene_django.rest_framework.mutation`）：在 `Meta.serializer_class` 里指定 DRF 序列化器，它会自动生成输入类型，用序列化器做校验和保存，校验错误通过返回值里的 `errors` 字段给出。这是 REST 和 GraphQL 共存期间复用业务规则的常用办法。更通用的做法是把规则下沉到 service 层（9.3 的 `place_order`），DRF 视图和 GraphQL mutation 都只做一层很薄的适配（9.4、9.5 就是这么写的）。
</details>

**16.** GraphQL 的 N+1，除了 `select_related` / `prefetch_related` 还有什么办法？

<details><summary>答案</summary>

DataLoader 批量加载：把同一层里多次"按 ID 查询"合并成一次 `IN` 查询。但 graphene 3 的 DataLoader（基于 `aiodataloader`）要求异步执行，graphene-django 自带的 `GraphQLView` 是同步的，用不上。所以在 graphene-django 里主要靠根查询预加载（9.3 的 `order_queryset`），再用测试锁死 SQL 次数。strawberry-django 自带查询优化器，会根据客户端选择的字段自动加上 `only` / `select_related` / `prefetch_related`，这是不少团队迁移过去的原因之一。
</details>

**17.** 所有请求都打到 `/graphql/`，怎么知道是哪个查询慢、哪个查询 SQL 多？

<details><summary>答案</summary>

按 `operationName` 打点，记录每次操作的耗时、SQL 条数和错误数；要求客户端给每个操作命名，未命名的查询单独告警或直接拒绝。

不要用 graphene 的字段中间件统计 SQL 耗时：resolver 返回的 QuerySet 是惰性的，SQL 在中间件返回之后才真正执行，测出来的时间不包含查询。下面在视图层用 `connection.execute_wrapper` 统计整次操作：

```python
import logging
import time

from django.db import connection
from graphene_django.views import GraphQLView

logger = logging.getLogger("graphql")


class ObservedGraphQLView(GraphQLView):
    def execute_graphql_request(self, request, data, query, variables, operation_name, show_graphiql=False):
        statements = []

        def record(execute, sql, params, many, context):
            statements.append(sql)
            return execute(sql, params, many, context)

        start = time.perf_counter()
        with connection.execute_wrapper(record):
            result = super().execute_graphql_request(request, data, query, variables, operation_name, show_graphiql)
        logger.info(
            "graphql op=%s sql=%d cost=%.1fms errors=%d",
            operation_name or "anonymous", len(statements), (time.perf_counter() - start) * 1000,
            len(result.errors or []) if result else 0,
        )
        return result
```

实测：用这个视图执行 9.5 的 `myOrders` 查询（会话登录），日志里是 `sql=4`。其中 2 条是订单查询；另外 2 条是 `require_user` 第一次访问 `request.user` 时读取会话和用户，用会话认证的请求每次都有这 2 条，统计时可以把它们当作固定开销。生产环境把它和 9.5 的 `SafeGraphQLView` 合并成一个类，日志再接入指标系统，按 `op` 做 P99 和 SQL 次数的看板。
</details>

**D. AWS：ECS、Lambda、API Gateway（JD："管理和优化 AWS ECS 上的容器化应用，编写和维护 Lambda 函数"）**

**18.** API Gateway 的 REST API、HTTP API、WebSocket API 怎么选？鉴权和限流怎么做？

<details><summary>答案</summary>

- **HTTP API**：更便宜、延迟更低，自带 JWT 授权器（直接对接 Cognito 或任何 OIDC 提供方），适合大多数转发到 Lambda 或 ALB 的场景；不支持使用计划和 API Key，不能直接挂 WAF，没有响应缓存。
- **REST API**：功能最全：使用计划加 API Key（按调用方分配配额）、WAF、请求校验、响应缓存、私有 API。
- **WebSocket API**：`$connect` / `$disconnect` / `$default` 路由，服务端通过 `@connections` 接口向客户端推消息；连接空闲 10 分钟或总时长满 2 小时会被断开。
- **鉴权**：IAM（SigV4 签名，适合服务间调用）、Cognito 用户池、JWT 授权器（HTTP API）、Lambda 授权器（自定义逻辑，例如查租户、校验签名；结果按 token 缓存，默认 300 秒，权限变更会有这段时间的延迟）。
- **限流**：账号级（默认 10,000 RPS）→ 阶段 / 路由级 → 使用计划（按 API Key）。应用自己也要限流（9.4 的 `ScopedRateThrottle`），网关限流挡不住单个慢接口拖垮数据库。
- **坑**：29 秒的集成超时不够大模型流式输出和长报表用。流式输出走 ALB 直连 ECS；长任务改成"提交任务 + 轮询或回调"。
</details>

**19.** Lambda 冷启动怎么排查和优化？

<details><summary>答案</summary>

- **排查**：CloudWatch 日志里每次调用的 `REPORT` 行，只有冷启动时才带 `Init Duration`，它就是初始化耗时；用 X-Ray 或 OpenTelemetry 看初始化阶段具体慢在哪里。2025-08 起，初始化阶段对所有函数都计费，冷启动慢同时意味着更贵。
- **优化**：缩小部署包（不把 pandas、NumPy 打进轻量函数）；重依赖延迟导入；SDK 客户端放在 handler 外复用（9.7）；适当加内存（CPU 按内存比例分配，往往更快而且不更贵）；用 arm64；SnapStart（Python 3.12+）或预置并发。
</details>

**20.** Lambda 的几种调用方式，失败后分别会怎样？

<details><summary>答案</summary>

- **同步调用**（API Gateway、SDK 的 `RequestResponse`）：不自动重试，错误直接返回给调用方，由调用方决定是否重试。
- **异步调用**（S3、SNS、EventBridge）：事件先进 Lambda 内部队列，失败默认再重试 2 次，事件最长保留 6 小时；配置失败目标（SQS、SNS、EventBridge、另一个 Lambda 或 S3）或死信队列，接住最终失败的事件。
- **事件源映射**（SQS、Kinesis、DynamoDB Stream，由 Lambda 轮询拉取）：
  - SQS：处理失败的消息在可见性超时后重新可见，超过 `maxReceiveCount` 进死信队列。
  - Kinesis / DynamoDB Stream：按分片顺序处理，一条失败会卡住整个分片，要配置 `BisectBatchOnFunctionError`、最大重试次数和失败目标。
- 三种情况都可能重复执行，所以处理逻辑必须幂等（9.7）。
</details>

**21.** ECS 发布新版本后任务一直起不来、反复启停，怎么排查？

<details><summary>答案</summary>

先看停止的任务的 `stoppedReason` 和容器退出码：

- `CannotPullContainerError`：执行角色没有 ECR 权限，或者私有子网既没有 NAT，也没有 ECR / S3 的 VPC 终端节点。
- `ResourceInitializationError`：读不到 Secrets Manager 或 SSM 参数（执行角色权限或网络问题）。
- 退出码 137：被 SIGKILL，多半是 OOM（内存上限太小、Gunicorn worker 太多、加载了大模型）。退出码 1：应用启动报错，看 CloudWatch 日志（缺配置、迁移没跑）。
- 健康检查失败：路径或端口不对、`ALLOWED_HOSTS` 问题（第 9 题），或者启动慢但 `healthCheckGracePeriodSeconds` 设得太短。

部署断路器触发后会自动回滚到上一个任务定义版本。复现时用同一个镜像本地 `docker run --env-file`，或者用 ECS Exec 进到容器里看（9.7）。
</details>

**22.** 同一个系统里，ECS 和 Lambda 怎么配合？

<details><summary>答案</summary>

```text
用户 → CloudFront → ALB → ECS Fargate（Django API，同步请求、SSE）
                           ├→ RDS PostgreSQL（经 RDS Proxy）
                           └→ ElastiCache Redis
Django 下单成功 → on_commit 发到 SQS / EventBridge → Lambda（发通知、同步搜索索引、写数仓）
用户上传文件 → S3 预签名 URL 直传 → S3 事件 → Lambda（解析、生成缩略图、文档切片）
EventBridge Scheduler → Lambda（定时对账、清理过期数据）
超过 15 分钟的批处理 → EventBridge 触发 ECS run-task
```

- **边界**：同步请求、需要连接池、长连接（SSE）的放 ECS；事件驱动、执行时间短、流量突发的放 Lambda。
- **代码共享**：业务规则放在公共包里，ECS 镜像和 Lambda 都依赖它。Lambda 需要业务数据时，优先调用内部 API 而不是直连数据库，这样连接数可控，权限边界也清楚。
- **链路追踪**：请求 ID / trace ID 放进消息属性，Lambda 的日志带上同一个 ID，一次下单能从 API 一路追到异步任务。
</details>

**23.** VPC、IAM、密钥管理这类"基础运维"问题会怎么问？

<details><summary>答案</summary>

- **网络**：ECS 任务和 RDS 放私有子网，只有 ALB 在公有子网；安全组按"ALB → 任务 → 数据库"逐层只放行上一层。私有子网访问 AWS 服务用 VPC 终端节点（S3、DynamoDB 的网关终端节点免费），比走 NAT 网关省流量费。
- **Lambda 访问 RDS** 要放进 VPC；2019 年起改用共享的 Hyperplane ENI，进 VPC 不再明显拖慢冷启动，但访问公网要经过 NAT。
- **IAM**：任务角色和执行角色分开（9.7）；按资源 ARN 授权，不用 `*`；开发人员用 IAM Identity Center 的临时凭证，CI 用 OIDC 联合（例如 GitHub Actions 直接换取临时凭证），不存长期 AccessKey。
- **密钥**：Secrets Manager 可以自动轮换 RDS 密码。ECS 用 `secrets` 注入的环境变量只在容器启动时读取一次，轮换后要滚动重启任务；或者应用在连接失败时重新拉取密钥。
</details>

**E. Docker 与 Linux（JD："熟练运用 Docker 开发、Debug，掌握常用 Linux 命令"）**

**24.** 容器停止时正在处理的请求被中断，或者停机总要等很久，为什么？

<details><summary>答案</summary>

`docker stop` 和 ECS 停止任务时，先给容器的 1 号进程发 SIGTERM，等待超时（Docker 默认 10 秒，ECS `stopTimeout` 默认 30 秒）后再发 SIGKILL。常见原因：

- `CMD` 用了 shell 形式（`CMD gunicorn ...`），或者入口脚本最后没有 `exec`，1 号进程变成 `/bin/sh`。它不会把 SIGTERM 转发给 Gunicorn，于是一直等到超时被强杀。改用 exec 形式（`CMD ["gunicorn", ...]`），入口脚本最后一行写 `exec "$@"`。
- 1 号进程不回收孤儿子进程，僵尸进程会越积越多：`docker run --init`，或者在 ECS 任务定义里设置 `linuxParameters.initProcessEnabled: true`，让 tini 做 1 号进程。
- Gunicorn 收到 SIGTERM 后会优雅退出，`--graceful-timeout` 要小于 `stopTimeout`，并且和 ALB 注销延迟对齐（9.7）。
</details>

**25.** 怎么在容器里调试 Django？

<details><summary>答案</summary>

- **日志**：`docker logs -f <容器>`；确认设置了 `PYTHONUNBUFFERED=1`，否则输出被缓冲，进程崩溃时最后几行日志会丢。
- **状态**：`docker inspect <容器>` 看 `State.OOMKilled`、`ExitCode`、环境变量和挂载；`docker stats` 看实时 CPU 和内存。
- **进入容器**：`docker exec -it <容器> sh`；ECS 上用 ECS Exec（9.7）。
- **断点调试**：用 debugpy 启动，`python -m debugpy --listen 0.0.0.0:5678 manage.py runserver 0.0.0.0:8000 --noreload`，映射 5678 端口后从 IDE 连接。`--noreload` 是因为自动重载会另起子进程，断点打不进去。
- **线上不停机排查**：`py-spy dump --pid <pid>` 打印所有线程栈，`py-spy top` 看热点函数。容器需要 `SYS_PTRACE` 能力（`docker run --cap-add SYS_PTRACE`，Fargate 任务定义里也可以加这一项）。
- **`breakpoint()` / pdb**：只适合 `docker run -it` 交互运行；设置 `PYTHONBREAKPOINT=0` 可以让遗留在代码里的断点全部失效。
</details>

**26.** 镜像 2 GB、每次构建 10 分钟，怎么优化？

<details><summary>答案</summary>

- 依赖层和代码层分开：先复制锁文件装依赖，再复制代码，改代码时依赖层能命中缓存。
- 多阶段构建，编译工具只留在构建阶段；用 `slim` 基础镜像；`.dockerignore` 排除 `.git`、测试数据和本地虚拟环境。
- BuildKit 缓存挂载（`RUN --mount=type=cache`，见 29.1），依赖变化时也不用重新下载全部包。
- 只做 CPU 推理时安装 CPU 版 PyTorch（`--index-url https://download.pytorch.org/whl/cpu`），能省掉几个 GB 的 CUDA 库。
- 用 `docker history` 或 dive 找出最大的层。
</details>

**27.** Linux 线上排查一般会问什么？

<details><summary>答案</summary>

常用命令见 6.1，下面是几个高频场景：

- **端口被占用**：`ss -lntp | grep 8000`，或 `lsof -i :8000`。
- **`Too many open files`**：用 `ulimit -n` 看上限，`ls /proc/<pid>/fd | wc -l` 看当前打开数；ECS 任务定义里用 `ulimits` 调整 `nofile`。根因常常是连接没有复用或没有关闭，例如每次请求都新建一个 HTTP 客户端。
- **磁盘满了但 `du` 找不到大文件**：有文件已被删除，但仍被进程打开（通常是日志）。用 `lsof +L1` 找出来，重启进程或截断文件。
- **权限**：`chown` / `chmod`；容器用非 root 用户运行时，挂载卷的属主要和容器内的 UID 对齐。
- **定时任务**：crontab 的格式是"分 时 日 月 周"；cron 的环境变量很少，脚本里要写绝对路径。systemd 用 `.timer` 单元，日志用 `journalctl` 看。云上优先用 EventBridge Scheduler。
- **服务管理**：`systemctl status gunicorn`、`journalctl -u gunicorn -f --since "10 min ago"`。
</details>

**F. 性能与高并发（JD 标签：服务性能优化、Nginx、PostgreSQL、Redis、Numpy、PyTorch）**

**28.** Gunicorn 的 worker 类型和数量怎么定？

<details><summary>答案</summary>

- **sync**：一个 worker 同时只处理一个请求，简单稳定，适合短请求和 CPU 型请求。**gthread**：每个 worker 开多个线程，适合 IO 多的 Django（数据库、外部 HTTP），每个线程各占一个数据库连接。**gevent**：通过猴子补丁实现协程，能扛大量慢 IO，但要求所有库都兼容补丁。**`uvicorn_worker.UvicornWorker`**：ASGI，用于异步视图和流式输出。
- **数量用利特尔法则估算**：同时在处理的请求数 ≈ QPS × 平均耗时。500 QPS、平均 200ms，大约 100 个并发请求，所有任务的 worker × 线程总数要大于 100 并留出余量，例如 4 个任务 × 3 个 worker × 10 个线程 = 120。
- **再核算数据库连接**：120 个线程最多就有 120 个连接，接近 RDS 上限时加 RDS Proxy（9.3）。
- 最后用 locust 或 k6 压测，看 P99 和 CPU，不要只看平均值。

```python
# gunicorn.conf.py
import gc
import os

bind = "0.0.0.0:8000"
# 容器里 os.cpu_count() 返回宿主机核数，不考虑 CPU 配额，所以 worker 数显式配置
workers = int(os.environ.get("WEB_CONCURRENCY", "3"))
worker_class = "gthread"
threads = int(os.environ.get("GUNICORN_THREADS", "8"))
timeout = 30
graceful_timeout = 25
# 必须大于 ALB 空闲超时（默认 60 秒），否则 ALB 可能复用一个刚被 Gunicorn 关闭的连接，返回 502
keepalive = 75
# 每个 worker 处理一定数量的请求后重启，兜底缓慢的内存泄漏；加抖动避免所有 worker 同时重启
max_requests = 2000
max_requests_jitter = 200
# 心跳文件放在内存盘：容器的 overlay 文件系统偶尔卡顿，会让 master 误判 worker 超时
worker_tmp_dir = "/dev/shm"
preload_app = True
# 只有在 ALB 后面、任务处于私有子网时才能这样配
forwarded_allow_ips = "*"
accesslog = "-"


def pre_fork(server, worker):
    gc.freeze()
```
</details>

**29.** Gunicorn 前面为什么常常要有 Nginx？Nginx 要配什么？

<details><summary>答案</summary>

同步 worker 一次只服务一个连接。慢客户端（弱网上传、慢速读取响应）会长时间占住 worker，几十个慢连接就能把服务拖垮（Slowloris 攻击就是这个原理）。Nginx 先把请求体完整收下，再把响应缓冲住慢慢发给客户端，worker 很快就能被释放。Nginx 同时负责 TLS、静态文件、请求体大小限制、超时和到上游的连接复用。

ECS 上很多团队只用 ALB（负责 TLS 和负载均衡）加 gthread 或异步 worker，静态文件交给 S3 + CloudFront；需要缓冲慢客户端、复杂路由或本地限流时，再在任务里加一个 Nginx 边车容器。

```nginx
upstream django {
    server 127.0.0.1:8000;
    keepalive 32;
}

server {
    listen 80;
    client_max_body_size 20m;
    client_body_timeout 15s;

    proxy_http_version 1.1;
    proxy_set_header Connection "";
    proxy_set_header Host $host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $http_x_forwarded_proto;
    proxy_read_timeout 30s;

    location /static/ {
        alias /app/staticfiles/;
        expires 30d;
    }

    location /api/chat/ {
        proxy_pass http://django;
        proxy_buffering off;
        proxy_read_timeout 300s;
    }

    location / {
        proxy_pass http://django;
    }
}
```

- `proxy_set_header` 统一写在 `server` 层：只要某个 `location` 自己写了一条 `proxy_set_header`，就不再继承上层的全部设置，很容易漏掉 `Host` 和 `X-Forwarded-For`。
- 到上游的长连接需要同时配置 `keepalive`、`proxy_http_version 1.1` 和清空 `Connection` 头。
- 流式接口关闭缓冲、拉长读超时；9.10 的视图返回了 `X-Accel-Buffering: no`，即使漏配 `proxy_buffering off` 也能逐块发出。
</details>

**30.** Django 服务里要跑 NumPy / PyTorch 模型推理，有哪些坑？

<details><summary>答案</summary>

- **内存翻倍**：每个 Gunicorn worker 各加载一份模型，4 个 worker 就是 4 份。`preload_app = True` 让 master 先加载再 fork，子进程通过写时复制共享内存页；但 CPython 的引用计数和 GC 会改写对象头，共享页会逐渐被复制，fork 前调用 `gc.freeze()` 能缓解。NumPy 数组和 PyTorch 张量的数据缓冲区不在对象头里，共享效果比大量纯 Python 对象好得多。
- **线程超额订阅**：NumPy（OpenBLAS / MKL）和 PyTorch 默认按 CPU 核数开线程。4 个 worker 各开 8 个线程，跑在 2 vCPU 的任务上会互相争抢，反而更慢。设置 `OMP_NUM_THREADS`、`MKL_NUM_THREADS`，或者调用 `torch.set_num_threads()`。
- **GPU**：CUDA 不能在 fork 之前初始化，否则子进程里会报错，所以 `preload_app` 不能和 GPU 模型一起用。GPU 推理应该拆成独立服务（vLLM、Triton 等，第 30–36 节），Django 通过 HTTP 调用。
- **GIL**：NumPy 和 PyTorch 的大部分计算会释放 GIL，所以 gthread worker 里的多线程推理能并行；纯 Python 的预处理代码不行。
- **向量化与批处理**：用 NumPy 的数组运算代替 Python 循环，通常快几十到上百倍；能攒批就批量推理，不要逐条推理。
- **结论**：小模型（分类、特征计算）可以放在 Django 进程里；大模型和 GPU 推理一律独立部署。
</details>

**31.** PostgreSQL 有哪些能力在 Django 里常用？

<details><summary>答案</summary>

`JSONField` 加 `GinIndex`，用于半结构化属性的查询；`ArrayField`；部分索引和表达式索引；`select_for_update(skip_locked=True)` 做任务抢占；`SearchVector` 全文检索（中文需要分词扩展）；pgvector 做向量检索（9.10、第 3 节）；`AddIndexConcurrently` 在线建索引；`pg_stat_statements` 找慢 SQL。在连接参数里设置语句超时，防止一条慢查询长期占住连接：`"OPTIONS": {"options": "-c statement_timeout=5000"}`（单位毫秒）。
</details>

**32.** JD 里的"如何治理 N+1、缓存穿透、限流、幂等"，在 Django 里分别怎么落地？

<details><summary>答案</summary>

- **N+1**：预加载，再用 `assertNumQueries` 锁死 SQL 次数（9.3、9.5）。
- **缓存**：`cache.get_or_set` 做旁路缓存，写操作后在 `on_commit` 里删缓存；穿透用缓存空值或布隆过滤器，击穿用互斥锁或提前刷新，雪崩用随机过期时间（2.5）。
- **限流**：网关层（API Gateway 使用计划、WAF 速率规则）→ 应用层（DRF `ScopedRateThrottle`，计数放 Redis）→ 下游保护（数据库连接上限、调用外部接口的并发信号量）。
- **幂等**：写接口要求客户端带 `Idempotency-Key`。最后一道是业务表唯一约束，冲突则返回第一次的结果；Redis 只做锁。消息消费用“业务 ID + 版本号”做键，同样落在唯一约束上（9.7）。
</details>

**G. 微服务与平台重构（JD："推动微服务架构演进；平台重构并能向后兼容"）**

**33.** 单体 Django 怎么拆成微服务？怎么保证兼容和数据一致？

<details><summary>答案</summary>

- **先别急着拆**：先在单体内部按业务边界整理 app（模块化单体），消除 app 之间直接 import 对方模型和跨 app 的 JOIN，改成调用对方的 service 接口。这一步做完，边界划得是否合理就很清楚了。
- **拆的顺序**：优先拆变化频繁、负载特征不同（文件处理、通知、搜索）、团队边界清晰的模块。
- **流量切换**：用绞杀者模式（9.8）。旧接口在单体里保留为门面，内部转调新服务，调用方没有感知。
- **数据**：每个服务拥有自己的数据库，别的服务不能直接读写它的表；迁移期间用 CDC 或双写同步数据；跨服务一致性用事件 + Outbox + Saga（7.4），接受最终一致。
- **通信**：查询类用同步调用（REST / gRPC），配超时、重试和熔断（26.3）；状态变化用事件异步通知（SQS、EventBridge、Kafka）。
- **警惕"分布式单体"**：服务拆开了，但每次发布还要几个服务一起改、一起上线，说明边界拆错了。
</details>

**34.** 要重构的模块完全没有测试，怎么保证重构前后行为一致？

<details><summary>答案</summary>

先写特征测试（characterization test，也叫 golden master）：不评判对错，只把现有行为原样记录下来。用脱敏后的线上真实请求回放旧代码，保存响应作为基准；重构后用同样的输入跑新代码，逐字段比对。出现差异时，要么是有意的 bug 修复（逐条确认后更新基准），要么就是回归。SQL 次数和响应时间也纳入对比，上线时再配合影子流量和金丝雀（9.8）。
</details>

**H. 系统设计（JD 列出的高频题，通用答题框架见第 47 节）**

**35.** 设计一个高并发的 Django API（例如大促下单）。

<details><summary>答案</summary>

- **接入**：CloudFront 缓存静态资源和可缓存的 GET → WAF / API Gateway 限流 → ALB → ECS，按 `ALBRequestCountPerTarget` 扩缩容，大促前提前扩容。
- **读**：商品详情走 Redis，热点 key 再加进程内缓存，过期时间加随机值；列表用游标分页；查询分流到只读副本（第 10 题）。
- **写**：库存先在 Redis 里用 Lua 脚本预扣，挡掉大部分请求；预扣成功的再进 SQS 削峰；消费端用条件更新 `stock__gte` 落库（9.3）；订单号由服务端生成，接口要求幂等键。
- **异步**：通知、积分、搜索索引都交给事件驱动的 Lambda（第 22 题）。
- **保护**：Gunicorn worker、数据库连接、下游并发全部设上限；超时、熔断、降级（大促时关掉推荐这类非核心功能）。
- **观测与压测**：按接口看 QPS、P99、错误率，Redis 库存和数据库库存定时对账告警；压测按预估峰值的 2–3 倍。
</details>

**36.** REST 迁移到 GraphQL 有哪些风险？

<details><summary>答案</summary>

迁移步骤见 9.10 之后的面试题第 7 题，风险和对策如下：

- N+1 和恶意复杂查询（9.5）：深度限制、预加载、SQL 次数测试。
- HTTP 缓存失效：持久化查询，或在应用层缓存。
- 监控粒度变粗：按 `operationName` 打点（第 17 题）。
- 权限从"按接口"变成"按类型和字段"，更容易漏：权限集中在 `get_queryset` 和 resolver 里，加专门的权限测试。
- 错误语义变了（HTTP 200 加 `errors`），原有按状态码配置的告警会失效。
- 文件上传需要额外约定（multipart 规范或改走 S3 预签名直传）。
- 团队学习成本。

缓解手段：先只迁只读查询，以 BFF 的形式聚合现有 service；schema 变更要评审，并在 CI 里做快照对比；高安全场景只接受持久化查询白名单。
</details>

**37.** Python 小版本和大版本升级，分别怎么落地？

<details><summary>答案</summary>

- **小版本**（例如 3.12.x → 3.12.y）：只包含 bug 修复和安全修复。跟随基础镜像更新，CI 通过后滚动发布，按月例行执行。
- **大版本**（例如 3.8 → 3.12）：按 9.9 的路线逐级升级，每一跳单独发布。
- **Lambda**：在新运行时上发布一个新版本，用别名按权重切流量（例如先切 10%），观察错误率后再全量。
- **怎么证明升级成功**：错误率、P99、内存、CPU 和基线对比没有劣化；弃用警告清零；旧镜像和旧任务定义随时可以切回去。
</details>

**I. 项目经历与沟通（JD："平台重构经验、Python 升级经验，方案实现前与团队充分沟通"）**

**38.** 讲一次你做过的平台重构或升级。（必问）

<details><summary>答案</summary>

按 STAR 结构讲，每一段都要有具体内容：

- **背景**：为什么必须做。例如 Python 3.8 停止安全更新、安全扫描不通过、依赖卡住升级、性能瓶颈。
- **目标**：要量化。例如零停机、对外接口零破坏、P99 不劣化。
- **方案**：升级路线、兼容策略、测试安全网、灰度方式；方案先写设计文档（背景、方案对比、接口定义、迁移计划、风险与回滚），评审通过后再动手。这正好对应 JD 里"实现前与团队充分沟通"。
- **最难的问题**：准备 1–2 个能讲 5 分钟的。例如某个 C 扩展没有新版本的 wheel；升级前逐个核对 GraphQL 和 DRF 的依赖，而不是凭记忆说 graphene-django 把 Django 卡在 5.2；pytz 换成 zoneinfo 后，历史数据的时间出现差异。
- **结果**：用数字说话。
- **复盘**：如果重做会怎么改。

准备好这几个追问："回滚过吗，为什么回滚？""怎么争取到业务方给的排期？""多个团队的调用方怎么推动迁移？"
</details>

**三、自我介绍（对齐这份 JD）**

通用骨架在 `02-面试流程与话术.md` 第 0.2 节。下面只留这份 Django JD 的稿。

> 面试官好，我叫 xx，有 x 年 Python 后端经验，主要用 Django。最近负责的是 xx 平台的重构和升级：把 Python 3.8 + Django 3.2 升级到 Python 3.12 + Django 5.2 LTS，过程中保持 REST 和 GraphQL 接口向后兼容，全程零停机；同时把服务迁到 AWS ECS Fargate，用 Lambda + SQS 处理文件解析、通知这类异步任务。性能方面，我治理了 DRF 和 GraphQL 接口的 N+1 问题，核心接口 P99 从 x 降到 y。我对 graphene-django 的实现原理比较熟，也做过在 Django 里接入大模型功能。今天希望重点聊聊重构和升级的经验。

经历和数字必须是自己真实做过的（第 51 节的原则）；没做过完整升级的，就讲自己做过的同类事情（例如某个核心依赖的大版本升级），再说明你会怎么按 9.9 的路线推进。

**四、反问面试官**

通用问法在 `02-面试流程与话术.md` 第 12 节。下面只留这个平台的问题。

- 平台现在的 Python、Django、graphene-django 是什么版本？升级计划进行到哪一步了，最大的阻碍是什么？
- REST 和 GraphQL 的调用方各有哪些？现在靠什么保证兼容（契约测试、schema 快照）？
- ECS 和 Lambda 各承载哪些业务？部署和回滚现在是怎么做的？
- 这个岗位入职后前三个月，最希望解决的问题是什么？

---
