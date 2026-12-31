/** Página del registro de auditoría y nombres de acciones. Los nombres se anidan según la acción del servidor (p. ej. auth.login). */
import type zhNs from "../zh/audit";
import type { Messages } from "../types";

export default {
  "auditLog": {
    "title": "Registro de auditoría",
    "desc": "Inicios de sesión, cuentas y permisos, proveedores de modelos, configuración, publicación y revisión. Los registros solo se añaden.",
    "search": "Buscar por actor o destino…",
    "allCategories": "Todas las categorías",
    "categories": {
      workflow: "Flujos",
      "auth": "Inicio de sesión",
      "user": "Usuarios",
      "role": "Roles",
      "permission": "Permisos",
      "menu": "Menús",
      "provider": "Proveedores",
      "model": "Modelos",
      "files": "DeepSeek files",
      "key": "Claves de API",
      "settings": "Configuración",
      "ldap": "LDAP",
      "oidc": "Inicio de sesión único",
      "package": "Capacidades",
      "review": "Revisión",
      "upstream": "Precarga",
      "npm_token": "Tokens npm",
      "token": "Tokens de acceso",
      "device": "Inicio de sesión de dispositivos",
      "asset": "Centro de capacidades",
      "connection": "Conexiones",
      "extension": "Extensiones",
      "connect": "Plugin de conexión de DSH",
      "dsh_release": "Distribución de DSH Desktop",
      "embed": "Incrustación entre sitios",
      "brand": "Marca de la empresa",
      "kb": "Base de conocimiento",
      "app_data": "Datos de aplicaciones",
      "data": "Hub de datos",
      "directory": "Directorio empresarial",
      "client": "Clientes de API",
      "audit": "Auditoría",
      "access_review": "Revisiones de acceso",
      "scim": "SCIM"
    },
    "colTime": "Hora",
    "colActor": "Actor",
    "colAction": "Acción",
    "colTarget": "Destino",
    "colDetail": "Detalles",
    "colIp": "IP",
    "colSource": "Origen",
    "allSources": "Todos los orígenes",
    "sources": {
      "web": "Web",
      "token": "Token",
      "agent": "Agente",
      "system": "Sistema",
      "client_credentials": "Credenciales de cliente"
    },
    "system": "Sistema",
    "anonymous": "Anónimo",
    "loadMore": "Cargar más",
    "noMore": "No hay más registros",
    "exportCsv": "Exportar CSV",
    "exportJsonl": "Exportar JSONL",
    "empty": "No hay registros que coincidan.",
    "actions": {
      workflow: {
        create: "Creó un flujo",
        import: "Importó un flujo",
        delete: "Eliminó un flujo",
        publish: "Publicó un flujo",
        assist: "Editó un flujo con IA",
        suspend: "Suspendió o reanudó un flujo",
        run: { create: "Ejecutó un flujo", cancel: "Detuvo una ejecución" },
        trigger: { save: "Guardó un activador", delete: "Eliminó un activador" },
        secret: { save: "Guardó un secreto del flujo", delete: "Eliminó un secreto del flujo" },
        key: { create: "Creó una clave API", delete: "Eliminó una clave API" },
        share: { request: "Solicitó compartir un flujo", resolve: "Revisó un flujo compartido", stop: "Dejó de compartir un flujo" },
        site: { request: "Solicitó una página del flujo", resolve: "Revisó una página del flujo", close: "Cerró una página del flujo" },
        transfer: { offer: "Ofreció transferir un flujo", resolve: "Respondió a una transferencia", cancel: "Canceló una transferencia" },
        collaborator: { add: "Añadió un colaborador", remove: "Quitó un colaborador" },
        node: { resolve: "Resolvió un paso interrumpido", respond: "Respondió a un paso humano" },
        tool: { run: "Ejecutó un flujo como herramienta" },
        policy: { save: "Cambió las reglas de flujos" },
        admin: { view: "Vio el flujo de un empleado" },
      },
      "auth": {
        "login": "Inició sesión",
        "login_failed": "Error de inicio de sesión",
        "password_change": "Cambió la contraseña",
        "mfa_enable": "Activó la autenticación multifactor",
        "mfa_disable": "Desactivó la autenticación multifactor",
        "mfa_reset": "Restableció la autenticación multifactor"
      },
      "user": {
        "create": "Creó un usuario",
        "update": "Actualizó un usuario",
        "roles": "Asignó roles",
        "quota": "Cambió la cuota",
        "create_bot": "Creó un bot",
        "roles_mapping_dropped": "Omitió roles excluyentes del mapeo",
      },
      "role": {
        "create": "Creó un rol",
        "update": "Actualizó un rol",
        "delete": "Eliminó un rol"
      },
      "permission": {
        "create": "Creó un permiso",
        "delete": "Eliminó un permiso"
      },
      "menu": {
        "change": "Cambió el menú"
      },
      "provider": {
        "create": "Añadió un proveedor",
        "update": "Actualizó un proveedor",
        "delete": "Eliminó un proveedor"
      },
      "model": {
        "change": "Cambió los modelos"
      },
      "key": {
        "create": "Creó una clave",
        "revoke": "Revocó una clave"
      },
      "settings": {
        "update": "Cambió la configuración"
      },
      "ldap": {
        "update": "Cambió la configuración LDAP",
        "sync": "Sincronización del directorio"
      },
      "package": {
        "publish": "Publicó",
        "status": "Cambió la disponibilidad",
        "edit": "Editó la ficha",
        "import_request": "Solicitó importación"
      },
      "review": {
        "approve": "Aprobó",
        "reject": "Rechazó"
      },
      "upstream": {
        "sync": "Precargó",
        "import": "Importó un paquete",
        "export": "Exportó un paquete"
      },
      "npm_token": {
        "create": "Creó un token npm",
        "revoke": "Revocó un token npm"
      },
      "token": {
        "create": "Creó un token",
        "issue": "Emitió un token",
        "revoke": "Revocó un token",
        "revoke_bulk": "Revocó tokens en bloque",
        "elevate": "Inició el modo de administración",
        "elevate_end": "Finalizó el modo de administración",
        "elevate_expire": "El modo de administración caducó",
        "refresh": "Renovó un token",
        "refresh_reuse": "Detectó reutilización de un token de actualización (familia revocada)"
      },
      "device": {
        "approve": "Autorizó un dispositivo",
        "deny": "Denegó un dispositivo"
      },
      "asset": {
        "create": "Creó una capacidad",
        "version": "Envió una versión",
        "edit": "Cambió la disponibilidad",
        "delete": "Eliminó una capacidad",
        "scope_request": "Solicitó mayor disponibilidad"
      },
      "hub": {
        "category": "Changed a capability category",
        "block": "Changed a block policy"
      },
      "connection": {
        "tool": "Configuró una herramienta de conexión",
        "request": "Solicitó una conexión",
        "credential_set": "Guardó una credencial de conexión",
        "credential_delete": "Eliminó una credencial de conexión",
        "credential_revoke": "Revocó la credencial de conexión de un empleado",
        "ee_jwt_rotate": "Rotó la clave de firma ee_jwt",
        "shared_credential_set": "Guardó una credencial compartida con nombre",
        "shared_credential_delete": "Eliminó una credencial compartida con nombre"
      },
      "extension": {
        "install": "Instaló o actualizó una extensión",
        "rollback": "Revirtió la versión de una extensión"
      },
      "connect": {
        "publish": "Publicó el plugin de conexión"
      },
      "oidc": {
        "update": "Cambió la configuración OIDC",
        "bind": "Vinculó una identidad SSO",
        "feishu_sync": "Sincronizó la organización de Feishu", "dingtalk_sync": "Sincronizó la organización de DingTalk", "identity_link": "Vinculó una identidad de Feishu / DingTalk", "identity_unlink": "Desvinculó una identidad de Feishu / DingTalk"
      },
      "scim": {
        "token_create": "Creó un token SCIM",
        "token_revoke": "Revocó un token SCIM"
      },
      "access": {
        "request": "Solicitó acceso"
      },
      "app": {
        "export": "Exportó una aplicación",
        "import": "Importó una aplicación"
      },
      "demo": {
        "clear": "Borró los datos de la demo",
        "import": "Importó los datos de la demo"
      },
      "feedback": {
        "vote": "Valoró una respuesta"
      },
      "dsh_release": {
        import: "Imported offline installer",
        "check": "Comprobó las versiones oficiales",
        "mirror": "Descargó el instalador",
        "mirror_failed": "Error de verificación del instalador",
        "recommend": "Estableció la versión recomendada",
        "push": "Actualizó la política de envío",
        "delete": "Eliminó el instalador local"
      },
      "brand": {
        "update": "Actualizó la marca de la empresa"
      },
      "data": {
        "upload": "Subió una tabla de datos",
        "drop": "Eliminó una tabla de datos",
        "dataset_create": "Creó un conjunto de datos",
        "dataset_update": "Editó un conjunto de datos",
        "dataset_delete": "Eliminó un conjunto de datos"
      },
      "app_data": {
        "insert": "Añadió datos de aplicación",
        "update": "Editó datos de aplicación",
        "delete": "Eliminó datos de aplicación",
        "export": "Exportó datos de aplicación"
      },
      "kb": {
        "create": "Creó una base de conocimiento",
        "edit": "Editó una base de conocimiento",
        "delete": "Eliminó una base de conocimiento",
        "doc_create": "Añadió un documento",
        "doc_edit": "Editó un documento",
        "doc_delete": "Eliminó un documento"
      },
      "embed": {
        "session_create": "Emitió un código de incrustación",
        "revoke": "Revocó una sesión de incrustación",
        "deny": "Denegó una solicitud de incrustación"
      },
      "directory": {
        "apply": "Registró el directorio empresarial"
      },
      "client": {
        "create": "Creó un cliente de API",
        "revoke": "Deshabilitó un cliente de API"
      },
      "files": {
        "upload": "Uploaded file",
        "delete": "Deleted file",
        "list": "Listed files"
      },
      "audit": {
        "export": "Exportó el registro de auditoría"
      },
      "access_review": {
        "create": "Creó una revisión de acceso",
        "decide": "Decidió un elemento de revisión",
        "close": "Cerró una revisión de acceso"
      }
    }
  }
} satisfies Messages<typeof zhNs>;
