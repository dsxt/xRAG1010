# Spring 与 Spring Boot

> 口径：2026-12-11。`02-后端工程/` 的深化篇之二。
> 定位：补 `后端基础/传统后端-Java.md` 第 5 章（开发框架）之外的 **Spring 机制细节**：Bean 生命周期、事务、自动装配、MVC 流程、依赖注入，以及 Spring AI 的边界。

## 1. Bean 生命周期

按顺序记这九步，面试能复述出来就够：

1. 实例化（构造器 / 工厂方法）
2. 属性赋值（依赖注入、setter）
3. `BeanNameAware` 等 Aware 接口回调（`BeanNameAware`、`BeanFactoryAware`、`ApplicationContextAware`）
4. `BeanPostProcessor` 前置处理
5. `@PostConstruct` 初始化方法
6. `InitializingBean.afterPropertiesSet()`
7. 自定义 init 方法
8. `BeanPostProcessor` 后置处理（**AOP 代理在这里生成**）
9. 使用与销毁（`@PreDestroy`、`DisposableBean`、自定义 destroy）

**两个高频追问**：

- **AOP 代理在哪一步生成**：`BeanPostProcessor` 的后置处理。所以在构造器里 `this.method()` 自调用不会走代理——事务、`@Async`、缓存全部失效。
- **循环依赖**：Spring Boot 2.6 起默认禁止循环引用，`spring.main.allow-circular-references` 默认是 false。允许之后，三级缓存（singletonObjects / earlySingletonObjects / singletonFactories）只能解 **setter 注入的单例**；构造器注入和原型（prototype）都解不了。优先拆开循环，不要靠把这个开关打开。

## 2. 事务

### 2.1 七种传播行为

| 传播 | 含义 |
| --- | --- |
| REQUIRED | 有则加入，没有则新建（默认） |
| SUPPORTS | 有则加入，没有则非事务执行 |
| MANDATORY | 有则加入，没有则报错 |
| REQUIRES_NEW | 总是新建，挂起当前事务 |
| NOT_SUPPORTED | 非事务执行，挂起当前事务 |
| NEVER | 非事务执行，有事务则报错 |
| NESTED | 有则嵌套子事务（savepoint），没有则同 REQUIRED |

### 2.2 REQUIRES_NEW vs NESTED

| 维度 | REQUIRES_NEW | NESTED |
| --- | --- | --- |
| 事务关系 | 全新独立事务 | 当前事务里的子事务（savepoint） |
| 内层回滚影响外层 | 不影响 | 子事务回滚不影响外层，**外层回滚会带走子事务** |
| 典型用途 | 必须独立提交的动作（记录日志、发通知） | 主流程里的局部可回滚步骤 |

**最容易错**：`REQUIRES_NEW` 挂起外层事务后各自提交，**外层回滚不影响内层**；`NESTED` 里**外层回滚会把内层一起回滚**。

### 2.3 事务失效的常见原因

- **自调用**：`this.method()` 不走代理。
- **非 public 方法**：`@Transactional` 默认只对 public 生效。
- **异常被吃掉**：`try { ... } catch (Exception e) {}` 吞掉后不会触发回滚（默认只对 `RuntimeException` 和 `Error` 回滚，`Exception` 要显式声明）。
- **跨线程**：新线程里没有原事务上下文。
- **同类中 `@Async` 与 `@Transactional` 混用**：代理语义变了。

## 3. 自动装配

| 版本 | 机制 |
| --- | --- |
| 早期 | `META-INF/spring.factories` 里的 `EnableAutoConfiguration` |
| Spring Boot 2.7 | 新文件 `META-INF/spring/org.springframework.boot.autoconfigure.AutoConfiguration.imports`，同时仍认 `spring.factories` |
| Spring Boot 3.0 起 | 自动配置不再读 `spring.factories` 里的 `EnableAutoConfiguration`。只认上一行的 imports 文件。`spring.factories` 里其他键不受影响 |

**原理**：启动时按配置导入自动配置类，再由 `@ConditionalOnClass`、`@ConditionalOnMissingBean`、`@ConditionalOnProperty` 等条件注解决定**哪些生效**。

**排查思路**：自动配置没生效时，先看条件注解——类路径里有没有这个类、容器里有没有同名 Bean、配置项有没有写。

## 4. Spring MVC 请求流程

```
DispatcherServlet
  → HandlerMapping（找哪个 Controller 方法）
  → HandlerAdapter（调用）
  → 参数解析与校验（HttpMessageConverter、@Valid）
  → 方法执行
  → 返回值处理（视图解析或 @ResponseBody 序列化）
  → 视图渲染 / 响应写出
```

**拦截器 vs 过滤器**：过滤器在 Servlet 容器层（更早），拦截器在 Spring MVC 层（`HandlerInterceptor`）；`@ControllerAdvice` 的异常处理在更后面。

## 5. 依赖注入

| 注解 | 按什么装配 |
| --- | --- |
| `@Autowired` | 先按类型，同类型多个再按名称 |
| `@Resource` | **先按名称**，没有名称再按类型（JSR-250） |
| `@Inject` | 按类型（JSR-330） |

**同类型多个 Bean 时**：`@Autowired` 需要 `@Qualifier` 指定；`@Resource(name="...")` 直接按名字。

**Bean 作用域**：`singleton`（默认）、`prototype`、`request`、`session`、`application`、`websocket`。Web 作用域的 Bean 不能在非 Web 环境里用。

## 6. Spring AI 的边界

面经里出现，但 `后端基础/传统后端-Java.md` 没有覆盖：

| 组件 | 作用 |
| --- | --- |
| `ChatClient` / `ChatModel` | 模型调用入口与适配 |
| `Advisor` 链 | 在调用前后插入检索、记忆、日志、安全等处理 |
| `PromptTemplate` | 提示词模板与变量 |
| `@Tool` / `ToolCallback` | 把 Java 方法暴露成模型可调用的工具 |
| `VectorStore` | 向量库抽象 |

**边界**：Spring AI 管的是**模型调用与工具接入**，不管 Agent 的状态机、幂等、预算、审批——那些仍在 `04-Agent架构/` 的生产口径里。不要把「接上 Spring AI」当成「做出了生产级 Agent」。面经里 Spring AI 2.0 的组件名和与 Spring Boot 的版本关系未核，不写进这张表。

## 7. 常见坑

- **自调用导致事务失效**：`this.someMethod()` 直接走对象本身，不过代理。
- **`@Transactional` 加在 private 方法上**：不生效。
- **异常类型不对**：默认只回滚 `RuntimeException` 和 `Error`，受检异常要 `rollbackFor`。
- **构造器注入的循环依赖**：三级缓存解不了，要改 setter 或引入 `@Lazy`。
- **`@Resource` 和 `@Autowired` 混用**：同类型多个 Bean 时报错方式不同。
- **把 Spring AI 的 Advisor 当成权限边界**：权限必须在确定性代码里判，不在 Advisor 链里靠模型自觉。

## 8. 自检问题

- 构造器注入的循环依赖能不能用三级缓存解？
- `REQUIRES_NEW` 和 `NESTED` 在外层回滚时行为差在哪？
- 自动配置没生效，先看哪三个条件？
- `@Autowired` 和 `@Resource` 在同类型多 Bean 时怎么选？
- `@Async` 和 `@Transactional` 同时标在一个方法上会发生什么？

## 9. 依据

- `后端基础/传统后端-Java.md` 第 5 章（开发框架）：容器怎么把应用拉起来、请求怎么走到方法、事务代理。
- 事务与幂等的生产口径：`04-Agent架构/16-口径总表.md` §7。
- Spring AI 与 Agent 的边界：`04-Agent架构/`、`07-安全与权限/`。

## 依据

以下页面于 2026-12-17 核对。

- Spring Framework 文档：<https://docs.spring.io/spring-framework/reference/index.html>
- 声明式事务：<https://docs.spring.io/spring-framework/reference/data-access/transaction.html>
- Spring Boot 文档：<https://docs.spring.io/spring-boot/reference/index.html>
